package bulkops

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"time"

	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// Compatibility: lists with several rows are sent in a PATCH right after the PUT
// that creates the object. Remove this once all supported API versions accept
// them in the PUT.
type createWithRows struct {
	object interface{}
	rows   interface{}
	trim   TrimRows
}

type TrimRows func(current map[string]interface{}) (interface{}, error)

type createRowsError struct {
	err error
}

func (e *createRowsError) Error() string {
	return fmt.Sprintf("the object was created, but %v", e.err)
}

func (e *createRowsError) Unwrap() error { return e.err }

func SendsCreateRowsSeparately(resourceType string) bool {
	config, exists := resourceRegistry[resourceType]
	return exists && SeparateCreateRows && config.HeaderSplitKey == "" && config.PreparePatch != nil && config.PatchFunc != nil
}

func separateCreateRows(operations map[string]interface{}) (map[string]interface{}, map[string]interface{}, map[string]TrimRows) {
	objects := make(map[string]interface{}, len(operations))
	rows := make(map[string]interface{})
	trims := make(map[string]TrimRows)
	for name, operation := range operations {
		if split, ok := operation.(createWithRows); ok {
			objects[name] = split.object
			if split.rows != nil {
				rows[name] = split.rows
			}
			if split.trim != nil {
				trims[name] = split.trim
			}
			continue
		}
		objects[name] = operation
	}
	return objects, rows, trims
}

// A row may only be trimmed from an object known to be new. Without that
// knowledge it could be a row somebody configured.
func withoutTrims(operations map[string]interface{}) {
	for name, operation := range operations {
		if split, ok := operation.(createWithRows); ok {
			split.trim = nil
			operations[name] = split
		}
	}
}

func (m *Manager) sendCreateRows(ctx context.Context, config BulkOperationConfig, rows map[string]interface{}) error {
	names := sortedNames(rows)
	tflog.Info(ctx, fmt.Sprintf("[BULK-OPS] Setting list entries of %d %s object(s) after creating them", len(names), config.ResourceType))

	if config.PrepareRows == nil || config.ExecuteRows == nil {
		return &createRowsError{fmt.Errorf("%s has no PATCH request", config.ResourceType)}
	}
	request, err := config.PrepareRows(rows)
	if err == nil {
		_, err = m.sendWithRetries(ctx, BulkOperationConfig{
			ResourceType:   config.ResourceType,
			OperationType:  "PATCH",
			ExecuteRequest: config.ExecuteRows,
		}, request)
	}
	if err != nil {
		return &createRowsError{fmt.Errorf("the request setting its list entries failed: %w", err)}
	}
	m.forgetResponses(config.ResourceType, names)
	return nil
}

func (m *Manager) trimCreatedRows(ctx context.Context, config BulkOperationConfig, trims map[string]TrimRows) {
	if config.PrepareRows == nil || config.ExecuteRows == nil || config.ReadBack == nil {
		return
	}
	surplus := m.surplusRows(ctx, config, trims)
	if len(surplus) == 0 {
		return
	}
	names := sortedNames(surplus)
	tflog.Info(ctx, fmt.Sprintf("[BULK-OPS] Removing default list entries of %d %s object(s) that are not configured", len(names), config.ResourceType))
	m.markAwaitingRows(config.ResourceType, names)

	request, err := config.PrepareRows(surplus)
	if err == nil {
		_, err = m.sendWithRetries(ctx, BulkOperationConfig{
			ResourceType:   config.ResourceType,
			OperationType:  "PATCH",
			ExecuteRequest: config.ExecuteRows,
		}, request)
	}
	if err != nil {
		tflog.Warn(ctx, fmt.Sprintf("[BULK-OPS] Could not remove default list entries of %s %v: %s", config.ResourceType, names, bulkErrorDetail(err)))
		return
	}

	m.markAwaitingRows(config.ResourceType, names)
	for attempt := 0; attempt <= PostOperationVerificationRetries; attempt++ {
		if attempt > 0 {
			time.Sleep(PostOperationVerificationBackoff)
		}
		if _, err = config.ReadBack(ctx); err != nil {
			continue
		}
		if surplus = m.surplusRows(ctx, config, trims); len(surplus) == 0 {
			return
		}
	}
	tflog.Warn(ctx, fmt.Sprintf("[BULK-OPS] The API still shows default list entries of %s %v after removing them (last read error: %v)", config.ResourceType, sortedNames(surplus), err))
}

func (m *Manager) surplusRows(ctx context.Context, config BulkOperationConfig, trims map[string]TrimRows) map[string]interface{} {
	surplus := make(map[string]interface{})
	for name, trim := range trims {
		current, cached := m.GetResourceResponse(config.ResourceType, name)
		if !cached {
			continue
		}
		value, err := trim(current)
		if err != nil {
			tflog.Warn(ctx, fmt.Sprintf("[BULK-OPS] Could not check the list entries of %s %s: %v", config.ResourceType, name, err))
			continue
		}
		if value != nil {
			surplus[name] = value
		}
	}
	return surplus
}

func (m *Manager) confirmCreateRows(ctx context.Context, config BulkOperationConfig, rows map[string]interface{}) ([]string, error) {
	names := sortedNames(rows)
	m.markAwaitingRows(config.ResourceType, names)

	var pending []string
	for _, name := range names {
		current, cached := m.GetResourceResponse(config.ResourceType, name)
		if !cached || !rowsShown(current, rows[name]) {
			pending = append(pending, name)
		}
	}
	var readErr error
	for attempt := 1; len(pending) > 0 && attempt <= PostOperationVerificationRetries; attempt++ {
		tflog.Warn(ctx, fmt.Sprintf("[BULK-OPS] The API doesn't show all list entries of %s %v yet; reading again", config.ResourceType, pending))
		time.Sleep(PostOperationVerificationBackoff)
		var current map[string]interface{}
		if current, readErr = config.ReadBack(ctx); readErr != nil {
			continue
		}
		var missing []string
		for _, name := range pending {
			if !rowsShown(current[name], rows[name]) {
				missing = append(missing, name)
			}
		}
		pending = missing
	}
	if len(pending) == 0 {
		return nil, nil
	}
	if readErr != nil {
		return pending, &createRowsError{fmt.Errorf("its list entries were sent but could not be confirmed: %w", readErr)}
	}
	return pending, &createRowsError{fmt.Errorf("the API accepted its list entries but doesn't show all of them (%s %v)", config.ResourceType, pending)}
}

func (m *Manager) createReadBack(config ResourceConfig) func(context.Context) (map[string]interface{}, error) {
	return func(ctx context.Context) (map[string]interface{}, error) {
		fetchCtx, cancel := context.WithTimeout(context.Background(), OperationTimeout)
		defer cancel()
		current, err := m.fetchResourceResponse(fetchCtx, ctx, config, nil)
		if err != nil {
			return nil, err
		}
		if res, exists := m.resources[config.ResourceType]; exists {
			m.cacheResourceResponse(ctx, config, res, nil, current)
		}
		return current, nil
	}
}

func (m *Manager) markAwaitingRows(resourceType string, names []string) {
	wanted := make(map[string]bool, len(names))
	for _, name := range names {
		wanted[name] = true
	}
	now := time.Now()
	m.operationMutex.Lock()
	defer m.operationMutex.Unlock()
	for _, op := range m.pendingOperations {
		if op.ResourceType == resourceType && op.OperationType == "PUT" && wanted[op.ResourceName] && op.Status == OperationExecuting {
			op.AwaitingRows = true
			op.ExecutionStartTime = now
		}
	}
}

func rowsShown(existing, rows interface{}) bool {
	encoded, err := json.Marshal(rows)
	if err != nil {
		return false
	}
	var submitted interface{}
	if err := json.Unmarshal(encoded, &submitted); err != nil {
		return false
	}
	return containsSubmitted(existing, submitted)
}

func containsSubmitted(existing, submitted interface{}) bool {
	switch want := submitted.(type) {
	case map[string]interface{}:
		have, ok := existing.(map[string]interface{})
		if !ok {
			return false
		}
		for key, value := range want {
			if !containsSubmitted(have[key], value) {
				return false
			}
		}
		return true
	case []interface{}:
		have, ok := existing.([]interface{})
		if !ok {
			return false
		}
		byIndex := make(map[interface{}]interface{}, len(have))
		for _, row := range have {
			if object, ok := row.(map[string]interface{}); ok {
				byIndex[object["index"]] = row
			}
		}
		for _, row := range want {
			object, ok := row.(map[string]interface{})
			if !ok || !containsSubmitted(byIndex[object["index"]], row) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(existing, submitted)
	}
}

func sortedNames[Value any](values map[string]Value) []string {
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func withoutNames(names, excluded []string) []string {
	skip := make(map[string]bool, len(excluded))
	for _, name := range excluded {
		skip[name] = true
	}
	var kept []string
	for _, name := range names {
		if !skip[name] {
			kept = append(kept, name)
		}
	}
	return kept
}
