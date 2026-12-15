package bulkops

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"terraform-provider-verity/internal/utils"
	"time"

	"github.com/google/uuid"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

type orderedExecutionState struct {
	manager             *Manager
	ctx                 context.Context
	diagnostics         *diag.Diagnostics
	operationsPerformed *bool
}

func (m *Manager) GetResourceOperationData(resourceType string) *ResourceOperationData {

	switch resourceType {
	case "acl_v4", "acl_v6":
		resourceType = "acl"
	}

	res, exists := m.resources[resourceType]
	if !exists {
		return nil
	}

	return &ResourceOperationData{
		PutOperations:    res.Put,
		PatchOperations:  res.Patch,
		DeleteOperations: &res.Delete,
		RecentOps:        &res.RecentOps,
		RecentOpTime:     &res.RecentOpTime,
	}

}

func (m *Manager) hasPendingOrRecentOperations(
	resourceType string,
) bool {
	m.mutex.Lock()
	defer m.mutex.Unlock()

	data := m.GetResourceOperationData(resourceType)
	if data == nil {
		return false
	}

	var hasPending bool
	if putMap, ok := data.PutOperations.(map[string]interface{}); ok {
		hasPending = hasPending || len(putMap) > 0
	} else {
		if v := reflect.ValueOf(data.PutOperations); v.IsValid() && !v.IsNil() {
			hasPending = hasPending || v.Len() > 0
		}
	}

	if patchMap, ok := data.PatchOperations.(map[string]interface{}); ok {
		hasPending = hasPending || len(patchMap) > 0
	} else {
		if v := reflect.ValueOf(data.PatchOperations); v.IsValid() && !v.IsNil() {
			hasPending = hasPending || v.Len() > 0
		}
	}

	hasPending = hasPending || (data.DeleteOperations != nil && len(*data.DeleteOperations) > 0)

	hasRecent := *data.RecentOps && time.Since(*data.RecentOpTime) < 5*time.Second

	return hasPending || hasRecent
}

var afterStoreHook func()

func (m *Manager) addOperation(
	ctx context.Context,
	resourceType string,
	resourceName string,
	storeKey string,
	operationType string,
	storeFunc func(),
	logDetails map[string]interface{},
) string {
	m.mutex.Lock()
	defer m.mutex.Unlock()

	storeFunc()

	if afterStoreHook != nil {
		afterStoreHook()
	}

	operationID := generateOperationID(resourceType, resourceName, operationType)
	m.operationMutex.Lock()
	defer m.operationMutex.Unlock()

	m.pendingOperations[operationID] = &Operation{
		ResourceType:  resourceType,
		ResourceName:  resourceName,
		StoreKey:      storeKey,
		OperationType: operationType,
		Status:        OperationPending,
	}

	m.operationWaitChannels[operationID] = make(chan struct{})

	now := time.Now()
	m.lastOperationTime = now
	if m.batchStartTime.IsZero() {
		m.batchStartTime = now
	}

	if logDetails != nil {
		logDetails["batch_size"] = m.getOperationCountLocked(resourceType, operationType)
		logDetails["operation_id"] = operationID
		tflog.Debug(ctx, fmt.Sprintf("Added %s to %s batch", resourceType, operationType), logDetails)
	}

	return operationID
}

func (m *Manager) executeBulkOperation(ctx context.Context, config BulkOperationConfig) diag.Diagnostics {
	var diagnostics diag.Diagnostics

	operations, resourceNames := config.ExtractOperations()

	if len(operations) == 0 {
		return diagnostics
	}

	if config.OperationType == "DELETE" {
		return m.deleteWithRounds(ctx, config, resourceNames, operations)
	}

	var filteredOperations map[string]interface{}
	var filteredResourceNames []string

	if config.OperationType == "PUT" && config.CheckPreExistence != nil {
		var err error
		filteredResourceNames, filteredOperations, err = config.CheckPreExistence(ctx, resourceNames, operations)
		if err != nil {
			tflog.Warn(ctx, fmt.Sprintf("Error checking for existing %s: %v - proceeding with all resources",
				config.ResourceType, err))
			filteredResourceNames = resourceNames
			filteredOperations = operations
			withoutTrims(filteredOperations)
		}

		if len(filteredOperations) == 0 && len(filteredResourceNames) > 0 {
			filteredOperations = make(map[string]interface{})
			for _, name := range filteredResourceNames {
				if val, ok := operations[name]; ok {
					filteredOperations[name] = val
				}
			}
		}

		if len(filteredResourceNames) == 0 {
			tflog.Info(ctx, fmt.Sprintf("All %s already exist, skipping bulk %s operation",
				config.ResourceType, config.OperationType))
			config.UpdateRecentOps()
			return diagnostics
		}
	} else {
		filteredOperations = operations
		filteredResourceNames = resourceNames
	}

	filteredOperations, rows, trims := separateCreateRows(filteredOperations)

	tflog.Debug(ctx, fmt.Sprintf("Executing bulk %s %s operation", config.ResourceType, config.OperationType),
		map[string]interface{}{
			fmt.Sprintf("%s_count", config.ResourceType): len(filteredOperations),
			fmt.Sprintf("%s_names", config.ResourceType): filteredResourceNames,
		})

	request, prepareErr := config.prepareRequest(filteredOperations)
	if prepareErr != nil {
		m.updateOperationStatuses(ctx, config.ResourceType, config.OperationType, filteredResourceNames, prepareErr)
		diagnostics.AddError(
			fmt.Sprintf("Failed to prepare bulk %s %s request", config.ResourceType, config.OperationType),
			prepareErr.Error(),
		)
		return diagnostics
	}

	m.markOperationsAsExecuting(config.ResourceType, config.OperationType, filteredResourceNames)

	apiResp, opErr := m.sendWithRetries(ctx, config, request)

	var rowsErr error
	if opErr == nil {
		m.markAwaitingRows(config.ResourceType, append(sortedNames(rows), sortedNames(trims)...))
		m.forgetResponses(config.ResourceType, sortedNames(trims))
	}
	if opErr == nil && len(rows) > 0 {
		rowsErr = m.sendCreateRows(ctx, config, rows)
	}

	if opErr == nil && apiResp != nil && config.ProcessResponse != nil {
		if processErr := config.ProcessResponse(ctx, apiResp, filteredOperations); processErr != nil {
			tflog.Warn(ctx, fmt.Sprintf("Post-processing failed for bulk %s %s operation: %v",
				config.ResourceType, config.OperationType, processErr))
		}
	}

	if opErr == nil && len(rows) > 0 {
		incomplete := sortedNames(rows)
		if rowsErr == nil {
			incomplete, rowsErr = m.confirmCreateRows(ctx, config, rows)
		}
		if rowsErr != nil {
			m.forgetResponses(config.ResourceType, incomplete)
			m.settleOperations(config.ResourceType, config.OperationType, incomplete, rowsErr, "")
			filteredResourceNames = withoutNames(filteredResourceNames, incomplete)
			for _, name := range incomplete {
				delete(trims, name)
			}
		}
	}
	if opErr == nil && len(trims) > 0 {
		m.trimCreatedRows(ctx, config, trims)
	}

	m.updateOperationStatuses(ctx, config.ResourceType, config.OperationType, filteredResourceNames, opErr)
	if rowsErr != nil {
		opErr = rowsErr
	}

	if opErr != nil {
		diagnostics.AddError(
			fmt.Sprintf("Failed to execute bulk %s %s operation", config.ResourceType, config.OperationType),
			bulkErrorDetail(opErr),
		)
		return diagnostics
	}

	config.UpdateRecentOps()
	return diagnostics
}

func generateOperationID(resourceType, resourceName, operationType string) string {
	return fmt.Sprintf("%s-%s-%s-%s", resourceType, resourceName, operationType, uuid.New().String())
}

func (m *Manager) WaitForOperation(ctx context.Context, operationID string, timeout time.Duration) error {
	m.operationMutex.Lock()
	waitCh, exists := m.operationWaitChannels[operationID]
	if !exists {
		m.operationMutex.Unlock()
		return fmt.Errorf("operation %s not found", operationID)
	}

	if closed, ok := m.closedChannels[operationID]; ok && closed {
		var err error
		if errorVal, hasError := m.operationErrors[operationID]; hasError {
			err = errorVal
		}
		m.operationMutex.Unlock()
		return err
	}
	m.operationMutex.Unlock()

	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-waitCh:

			m.operationMutex.Lock()
			defer m.operationMutex.Unlock()

			if err, hasError := m.operationErrors[operationID]; hasError {
				return err
			}
			return nil

		case <-ticker.C:

			m.operationMutex.Lock()
			op, opExists := m.pendingOperations[operationID]
			if opExists && op != nil && !op.ExecutionStartTime.IsZero() {

				elapsed := time.Since(op.ExecutionStartTime)
				if elapsed >= timeout {
					err := m.abandonLocked(operationID, fmt.Errorf("timeout waiting for operation %s (elapsed %v since execution started)", operationID, elapsed))
					m.operationMutex.Unlock()
					return err
				}
			}
			m.operationMutex.Unlock()

		case <-ctx.Done():
			m.operationMutex.Lock()
			defer m.operationMutex.Unlock()
			return m.abandonLocked(operationID, ctx.Err())
		}
	}
}

func (m *Manager) abandonLocked(operationID string, reason error) error {
	if _, settled := m.operationResults[operationID]; settled {
		return m.operationErrors[operationID]
	}
	op := m.pendingOperations[operationID]
	if op == nil {
		return reason
	}
	op.Abandoned = true
	if op.AwaitingRows {
		return &createRowsError{fmt.Errorf("waiting for its list entries was interrupted: %w", reason)}
	}
	return reason
}

func (m *Manager) updateOperationStatuses(ctx context.Context, resourceType, operationType string, resourceNames []string, opErr error) {
	var idsToClose []string

	m.operationMutex.Lock()

	resourceMap := make(map[string]bool)
	for _, name := range resourceNames {
		resourceMap[name] = true
	}

	for opID, op := range m.pendingOperations {
		matchesResourceType := false
		if resourceType == "acl_v4" || resourceType == "acl_v6" {

			matchesResourceType = op.ResourceType == "acl"
		} else {
			matchesResourceType = op.ResourceType == resourceType
		}

		if matchesResourceType && op.OperationType == operationType {

			if operationType == "PUT" && op.Status != OperationPending && op.Status != OperationExecuting {
				continue
			}

			if resourceMap[op.ResourceName] {
				updatedOp := op
				if m.isHeldLocked(op.ResourceType, operationType, op.ResourceName) {
					if opErr == nil {
						op.ExecutionStartTime = time.Time{}
						continue
					}
					delete(m.heldPuts, op.ResourceName)
				}
				if opErr == nil {

					updatedOp.Status = OperationSucceeded
					m.pendingOperations[opID] = updatedOp
					m.operationResults[opID] = true
				} else {

					updatedOp.Status = OperationFailed
					updatedOp.Error = opErr
					m.pendingOperations[opID] = updatedOp
					m.operationErrors[opID] = opErr
					m.operationResults[opID] = false
				}
				idsToClose = append(idsToClose, opID)
			}
		}
	}

	m.operationMutex.Unlock()

	for _, opID := range idsToClose {
		m.safeCloseChannel(opID, false)
	}
}

func (m *Manager) settleOperations(resourceType, operationType string, names []string, opErr error, warning string) {
	wanted := make(map[string]bool, len(names))
	for _, name := range names {
		wanted[name] = true
	}
	var idsToClose []string

	m.operationMutex.Lock()
	for opID, op := range m.pendingOperations {
		matchesType := op.ResourceType == resourceType
		if resourceType == "acl_v4" || resourceType == "acl_v6" {
			matchesType = op.ResourceType == "acl"
		}
		if !matchesType || op.OperationType != operationType || !wanted[op.ResourceName] {
			continue
		}
		if op.Status != OperationPending && op.Status != OperationExecuting {
			continue
		}
		if opErr != nil {
			op.Status = OperationFailed
			op.Error = opErr
			m.operationErrors[opID] = opErr
			m.operationResults[opID] = false
		} else {
			op.Status = OperationSucceeded
			op.Warning = warning
			m.operationResults[opID] = true
		}
		idsToClose = append(idsToClose, opID)
	}
	m.operationMutex.Unlock()

	for _, opID := range idsToClose {
		m.safeCloseChannel(opID, false)
	}
}

func (m *Manager) OperationWarning(operationID string) string {
	m.operationMutex.Lock()
	defer m.operationMutex.Unlock()
	if op := m.pendingOperations[operationID]; op != nil {
		return op.Warning
	}
	return ""
}

func (m *Manager) markOperationsAsExecuting(resourceType, operationType string, resourceNames []string) {
	m.operationMutex.Lock()
	defer m.operationMutex.Unlock()

	startTime := time.Now()
	resourceMap := make(map[string]bool)
	for _, name := range resourceNames {
		resourceMap[name] = true
	}

	for opID, op := range m.pendingOperations {
		matchesResourceType := false
		if resourceType == "acl_v4" || resourceType == "acl_v6" {
			matchesResourceType = op.ResourceType == "acl"
		} else {
			matchesResourceType = op.ResourceType == resourceType
		}

		if matchesResourceType && op.OperationType == operationType && op.Status == OperationPending {
			if resourceMap[op.ResourceName] {
				op.Status = OperationExecuting
				op.ExecutionStartTime = startTime
				m.pendingOperations[opID] = op
			}
		}
	}
}

func (m *Manager) WaitAndFlushAllOperations(ctx context.Context) diag.Diagnostics {
	var allDiags diag.Diagnostics

	initialWaitDeadline := MaxBatchDelay
	checkInterval := 500 * time.Millisecond
	elapsed := time.Duration(0)

	tflog.Info(ctx, "[BULK-OPS] Stage barrier activated — waiting for operations from concurrent resources")

	for elapsed < initialWaitDeadline {
		if m.hasPendingOperations() {
			tflog.Debug(ctx, fmt.Sprintf("Stage barrier: operations detected after %v", elapsed))
			break
		}
		time.Sleep(checkInterval)
		elapsed += checkInterval
	}

	if !m.hasPendingOperations() {
		tflog.Info(ctx, "[BULK-OPS] Stage barrier: no operations arrived during initial wait — proceeding to next stage")
		return allDiags
	}

	const maxFlushCycles = 200
	const requiredQuietPeriods = 3
	consecutiveQuiet := 0

	for cycle := 0; cycle < maxFlushCycles; cycle++ {
		tflog.Debug(ctx, fmt.Sprintf("Stage barrier: flush cycle %d (quiet streak: %d/%d)", cycle, consecutiveQuiet, requiredQuietPeriods))

		diags := m.ExecuteAllPendingOperations(ctx)
		allDiags.Append(diags...)
		if diags.HasError() {
			return allDiags
		}

		time.Sleep(BatchCollectionWindow)

		if m.hasPendingOperations() {
			consecutiveQuiet = 0
			continue
		}

		consecutiveQuiet++
		if consecutiveQuiet >= requiredQuietPeriods {
			tflog.Info(ctx, fmt.Sprintf("[BULK-OPS] Stage barrier: all operations flushed (%d quiet periods confirmed) — proceeding to next stage", requiredQuietPeriods))
			break
		}
	}

	return allDiags
}

func (m *Manager) refreshAllResourceCaches(ctx context.Context) {
	if m.clearCacheFunc == nil || m.contextProvider == nil {
		return
	}
	for _, cacheKey := range finalCacheRefreshKeys {
		m.clearCacheFunc(ctx, m.contextProvider(), cacheKey)
	}
}

func (m *Manager) ExecuteAllPendingOperations(ctx context.Context) diag.Diagnostics {

	m.executionMutex.Lock()
	defer m.executionMutex.Unlock()

	var diagnostics diag.Diagnostics
	anyOperationsPerformed := false

	const maxPasses = 100
	for pass := 0; pass < maxPasses; pass++ {
		tflog.Info(ctx, fmt.Sprintf("[BULK-OPS] ExecuteAllPendingOperations pass %d — checking for queued operations", pass))

		if time.Since(m.lastOperationTime) < BatchCollectionWindow {
			remaining := BatchCollectionWindow - time.Since(m.lastOperationTime)
			tflog.Debug(ctx, fmt.Sprintf("Pass %d: Waiting %v to collect more operations before executing", pass, remaining))
			time.Sleep(remaining)
		}

		var opsDiags diag.Diagnostics
		var operationsPerformed bool

		switch m.mode {
		case "datacenter":
			tflog.Debug(ctx, fmt.Sprintf("Pass %d: Executing pending operations in 'datacenter' mode", pass))
			opsDiags, operationsPerformed = m.ExecuteDatacenterOperations(ctx)
		case "campus":
			tflog.Debug(ctx, fmt.Sprintf("Pass %d: Executing pending operations in 'campus' mode", pass))
			opsDiags, operationsPerformed = m.ExecuteCampusOperations(ctx)
		default:
			tflog.Warn(ctx, fmt.Sprintf("Unknown mode '%s', defaulting to 'datacenter' mode", m.mode))
			opsDiags, operationsPerformed = m.ExecuteDatacenterOperations(ctx)
		}

		diagnostics.Append(opsDiags...)

		if operationsPerformed {
			anyOperationsPerformed = true
		}

		if opsDiags.HasError() {
			tflog.Debug(ctx, fmt.Sprintf("Pass %d: Stopping due to errors", pass))
			break
		}

		if !operationsPerformed {
			tflog.Debug(ctx, fmt.Sprintf("Pass %d: No operations performed, done", pass))
			break
		}

		time.Sleep(BatchCollectionWindow)

		if !m.hasPendingOperations() {
			tflog.Debug(ctx, fmt.Sprintf("Pass %d: No more pending operations, done", pass))
			break
		}

		tflog.Debug(ctx, fmt.Sprintf("Pass %d: More operations arrived during execution, starting next pass", pass))
	}

	if anyOperationsPerformed {
		waitDuration := 800 * time.Millisecond
		tflog.Debug(ctx, fmt.Sprintf("Waiting %v for all operations to propagate before final cache refresh", waitDuration))
		time.Sleep(waitDuration)

		tflog.Debug(ctx, "Final cache clear after all operations to ensure verification with fresh data")
		m.refreshAllResourceCaches(ctx)
	}

	return diagnostics
}

func (s orderedExecutionState) execute(opType string, count int, execFunc func(context.Context) diag.Diagnostics, resourceName string) bool {
	if count == 0 {
		return true
	}

	tflog.Info(s.ctx, fmt.Sprintf("[BULK-OPS] >>> Proceeding with %s %s for %d resource(s) — sending API request...", resourceName, opType, count))
	diags := execFunc(s.ctx)
	s.diagnostics.Append(diags...)
	if diags.HasError() && opType == "DELETE" {
		tflog.Error(s.ctx, fmt.Sprintf("[BULK-OPS] <<< FAILED %s %s — continuing with the remaining DELETE types", resourceName, opType))
		*s.operationsPerformed = true
		return true
	}
	if diags.HasError() {
		tflog.Error(s.ctx, fmt.Sprintf("[BULK-OPS] <<< FAILED %s %s — aborting remaining operations", resourceName, opType))
		s.manager.FailAllPendingOperations(s.ctx, fmt.Errorf("the %s %s request failed: %s", resourceName, opType, firstErrorDetail(diags)))
		return false
	}

	tflog.Info(s.ctx, fmt.Sprintf("[BULK-OPS] <<< Completed %s %s for %d resource(s) — success, moving to next type", resourceName, opType, count))
	*s.operationsPerformed = true
	return true
}

func (s orderedExecutionState) restoreMatchVrf() bool {
	err := s.manager.restoreMatchVrf(s.ctx)
	if err == nil {
		return true
	}
	*s.operationsPerformed = true
	s.diagnostics.AddError("Failed to set match_vrf on route map clauses", err.Error())
	tflog.Error(s.ctx, fmt.Sprintf("[BULK-OPS] <<< FAILED route_map_clause match_vrf restore — aborting remaining operations: %v", err))
	s.manager.failHeld(err)
	s.manager.FailAllPendingOperations(s.ctx, err)
	return false
}

func (s orderedExecutionState) executeSequence(opType string, resourceTypes []string) bool {
	for _, resourceType := range resourceTypes {
		if !s.execute(opType, s.manager.getOperationCount(resourceType, opType), func(ctx context.Context) diag.Diagnostics {
			return s.manager.ExecuteBulk(ctx, resourceType, opType)
		}, resourceType) {
			return false
		}
	}
	return true
}

func (m *Manager) ExecuteDatacenterOperations(ctx context.Context) (diag.Diagnostics, bool) {
	var diagnostics diag.Diagnostics
	operationsPerformed := false
	execution := orderedExecutionState{m, ctx, &diagnostics, &operationsPerformed}

	head, tail := splitAfter(datacenterPutOrder, "tenant")
	m.armMatchVrfHold()
	defer m.disarmMatchVrfHold(fmt.Errorf("match_vrf was not set because the apply stopped before the tenant step completed"))
	if !execution.executeSequence("PUT", head) {
		m.failHeld(fmt.Errorf("match_vrf was not set because a PUT request in the same apply failed: %s", firstErrorDetail(diagnostics)))
		return diagnostics, operationsPerformed
	}
	if !execution.restoreMatchVrf() {
		return diagnostics, operationsPerformed
	}
	if !execution.executeSequence("PUT", tail) {
		return diagnostics, operationsPerformed
	}

	if !execution.executeSequence("PATCH", datacenterPatchOrder) {
		return diagnostics, operationsPerformed
	}

	m.clearMatchVrfBeforeDeletes(ctx)
	if !execution.executeSequence("DELETE", datacenterDeleteOrder) {
		return diagnostics, operationsPerformed
	}

	return diagnostics, operationsPerformed
}

func (m *Manager) ExecuteCampusOperations(ctx context.Context) (diag.Diagnostics, bool) {
	var diagnostics diag.Diagnostics
	operationsPerformed := false
	execution := orderedExecutionState{m, ctx, &diagnostics, &operationsPerformed}

	if !execution.executeSequence("PUT", campusPutOrder) {
		return diagnostics, operationsPerformed
	}

	if !execution.executeSequence("PATCH", campusPatchOrder) {
		return diagnostics, operationsPerformed
	}

	m.clearMatchVrfBeforeDeletes(ctx)
	if !execution.executeSequence("DELETE", campusDeleteOrder) {
		return diagnostics, operationsPerformed
	}

	return diagnostics, operationsPerformed
}

func (m *Manager) ShouldExecuteOperations(ctx context.Context) bool {
	m.mutex.Lock()
	defer m.mutex.Unlock()

	if !m.hasPendingOperationsLocked() {
		return false
	}

	elapsedSinceLast := time.Since(m.lastOperationTime)
	elapsedSinceBatchStart := time.Since(m.batchStartTime)

	if elapsedSinceLast < BatchCollectionWindow && elapsedSinceBatchStart < MaxBatchDelay {
		return false
	}

	return true
}

func (m *Manager) pendingOperationSummaryLocked() (int, map[string]interface{}) {
	totalCount := 0
	summary := make(map[string]interface{})

	for resourceType, operations := range m.resources {
		putCount := len(operations.Put)
		patchCount := len(operations.Patch)
		deleteCount := len(operations.Delete)
		totalCount += putCount + patchCount + deleteCount

		if putCount > 0 {
			summary[resourceType+"_put_count"] = putCount
		}
		if patchCount > 0 {
			summary[resourceType+"_patch_count"] = patchCount
		}
		if deleteCount > 0 {
			summary[resourceType+"_delete_count"] = deleteCount
		}
	}

	summary["total_count"] = totalCount
	return totalCount, summary
}

func (m *Manager) ExecuteIfMultipleOperations(ctx context.Context) diag.Diagnostics {
	m.mutex.Lock()
	totalCount, summary := m.pendingOperationSummaryLocked()
	m.mutex.Unlock()

	if totalCount == 0 {
		return nil
	}

	tflog.Debug(ctx, "Multiple operations detected, executing in sequence", summary)
	return m.ExecuteAllPendingOperations(ctx)
}

func bulkErrorDetail(err error) string {
	if reason := utils.APIErrorMessage(err); reason != "" {
		return fmt.Sprintf("Error: %s\nDetails: %s", err, reason)
	}
	return fmt.Sprintf("Error: %s", err)
}

func (m *Manager) sendWithRetries(ctx context.Context, config BulkOperationConfig, request interface{}) (*http.Response, error) {
	retryConfig := utils.DefaultRetryConfig()
	var opErr error
	var apiResp *http.Response

	for retry := 0; retry < retryConfig.MaxRetries; retry++ {
		if retry > 0 {
			delayTime := utils.CalculateBackoff(retry, retryConfig)
			tflog.Debug(ctx, fmt.Sprintf("Retrying bulk %s %s operation after %v",
				config.ResourceType, config.OperationType, delayTime))
			time.Sleep(delayTime)
		}

		apiCtx, cancel := context.WithTimeout(context.Background(), OperationTimeout)
		apiResp, opErr = config.ExecuteRequest(apiCtx, request)
		cancel()

		if opErr == nil {
			break
		}

		if !utils.IsRetriableError(opErr) {
			break
		}

		delayTime := utils.CalculateBackoff(retry, retryConfig)
		tflog.Debug(ctx, fmt.Sprintf("Bulk %s %s operation failed with retriable error, retrying",
			config.ResourceType, config.OperationType),
			map[string]interface{}{
				"attempt":     retry + 1,
				"error":       opErr.Error(),
				"delay_ms":    delayTime.Milliseconds(),
				"max_retries": retryConfig.MaxRetries,
			})
	}
	return apiResp, opErr
}

func firstErrorDetail(diags diag.Diagnostics) string {
	for _, d := range diags {
		if d.Severity() == diag.SeverityError {
			return strings.Join(strings.Fields(strings.ReplaceAll(d.Detail(), "\n", "; ")), " ")
		}
	}
	return "unknown error"
}
