package bulkops

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
)

func (m *Manager) AddPut(ctx context.Context, resourceType, resourceName string, props interface{}, headerParams ...map[string]string) string {
	var params map[string]string
	if len(headerParams) > 0 {
		params = headerParams[0]
	}
	return m.addGenericOperation(ctx, resourceType, resourceName, "PUT", props, params)
}

func (m *Manager) AddPatch(ctx context.Context, resourceType, resourceName string, props interface{}, headerParams ...map[string]string) string {
	var params map[string]string
	if len(headerParams) > 0 {
		params = headerParams[0]
	}
	return m.addGenericOperation(ctx, resourceType, resourceName, "PATCH", props, params)
}

func (m *Manager) AddDelete(ctx context.Context, resourceType, resourceName string, headerParams ...map[string]string) string {
	var params map[string]string
	if len(headerParams) > 0 {
		params = headerParams[0]
	}
	return m.addGenericOperation(ctx, resourceType, resourceName, "DELETE", nil, params)
}

func (m *Manager) addGenericOperation(ctx context.Context, resourceType, resourceName, operationType string, props interface{}, headerParams map[string]string) string {

	storeKey := resourceName
	if config, exists := resourceRegistry[resourceType]; exists && config.HeaderSplitKey != "" && headerParams != nil {
		if headerValue, exists := headerParams[config.HeaderSplitKey]; exists && headerValue != "" {
			storeKey = fmt.Sprintf("%s_%s%s", resourceName, config.HeaderSplitKey, headerValue)
		}
	}

	storeFunc := func() {
		m.storeOperationLocked(resourceType, storeKey, operationType, props)

		if len(headerParams) > 0 {
			if m.resourceHeaderParams == nil {
				m.resourceHeaderParams = make(map[string]map[string]string)
			}
			if m.resourceOriginalNames == nil {
				m.resourceOriginalNames = make(map[string]string)
			}
			paramKey := fmt.Sprintf("%s:%s", resourceType, storeKey)
			m.resourceHeaderParams[paramKey] = headerParams

			if storeKey != resourceName {
				m.resourceOriginalNames[paramKey] = resourceName
			}
		}
	}

	logDetails := map[string]interface{}{
		fmt.Sprintf("%s_name", resourceType): resourceName,
	}

	for key, value := range headerParams {
		logDetails[key] = value
	}

	return m.addOperation(ctx, resourceType, resourceName, storeKey, operationType, storeFunc, logDetails)
}

func (m *Manager) ExecuteBulk(ctx context.Context, resourceType, operationType string) diag.Diagnostics {
	config, exists := resourceRegistry[resourceType]
	if !exists {
		var diags diag.Diagnostics
		diags.AddError("Unknown resource type", fmt.Sprintf("Resource type %s is not registered", resourceType))
		return diags
	}

	if config.HeaderSplitKey != "" {
		return m.executeBulkWithHeaderSplit(ctx, resourceType, operationType, config)
	}

	extract := m.createExtractor(resourceType, operationType)
	return m.executeBulkOperation(ctx, BulkOperationConfig{
		ResourceType:  resourceType,
		OperationType: operationType,
		ExtractOperations: func() (map[string]interface{}, []string) {
			operations, names := extract()
			if resourceType == routeMapClauseType && operationType == "PUT" {
				m.holdMatchVrfAtExtraction(ctx, operations)
			}
			m.noteFlush(ctx, resourceType, operationType, len(names))
			return operations, names
		},
		CheckPreExistence:       m.createPreExistenceChecker(config, operationType),
		PrepareRequest:          m.createRequestPreparer(config, operationType),
		PrepareRequestWithError: m.createRequestPreparerWithError(config, operationType),
		ExecuteRequest:          m.createRequestExecutor(config, operationType),
		ProcessResponse:         m.createResponseProcessor(config, operationType),
		UpdateRecentOps:         m.createRecentOpsUpdater(resourceType),
		PrepareRows:             m.createRequestPreparerWithError(config, "PATCH"),
		ExecuteRows:             m.createRequestExecutor(config, "PATCH"),
		ReadBack:                m.createReadBack(config),
	})
}

func (m *Manager) executeBulkWithHeaderSplit(ctx context.Context, resourceType, operationType string, config ResourceConfig) diag.Diagnostics {
	var diagnostics diag.Diagnostics
	m.mutex.Lock()

	res, exists := m.resources[resourceType]
	if !exists {
		m.mutex.Unlock()
		return diagnostics
	}

	var originalOperations map[string]interface{}
	switch operationType {
	case "PUT":
		if res.Put == nil {
			m.mutex.Unlock()
			return diagnostics
		}
		originalOperations = make(map[string]interface{})
		for k, v := range res.Put {
			originalOperations[k] = v
		}
		res.Put = make(map[string]interface{})
	case "PATCH":
		if res.Patch == nil {
			m.mutex.Unlock()
			return diagnostics
		}
		originalOperations = make(map[string]interface{})
		for k, v := range res.Patch {
			originalOperations[k] = v
		}
		res.Patch = make(map[string]interface{})
	case "DELETE":
		if len(res.Delete) == 0 {
			m.mutex.Unlock()
			return diagnostics
		}
		claims := m.claimDeleteOperationsLocked(resourceType, res.Delete)
		originalOperations = make(map[string]interface{})
		for _, name := range res.Delete {
			originalOperations[name] = claims[name]
		}
		res.Delete = res.Delete[:0]
	}

	headerValues := make(map[string]string)
	originalNames := make(map[string]string)
	for k := range originalOperations {
		paramKey := fmt.Sprintf("%s:%s", resourceType, k)
		if params, exists := m.resourceHeaderParams[paramKey]; exists {
			if headerValue, ok := params[config.HeaderSplitKey]; ok {
				headerValues[k] = headerValue
			}
		}

		if origName, exists := m.resourceOriginalNames[paramKey]; exists {
			originalNames[k] = origName
		} else {

			originalNames[k] = k
		}

		delete(m.resourceHeaderParams, paramKey)
		delete(m.resourceOriginalNames, paramKey)
	}
	m.mutex.Unlock()

	if len(originalOperations) == 0 {
		return diagnostics
	}
	m.noteFlush(ctx, resourceType, operationType, len(originalOperations))

	groupedOps := make(map[string]map[string]interface{})
	for compositeKey, props := range originalOperations {
		headerValue := headerValues[compositeKey]
		originalName := originalNames[compositeKey]

		if groupedOps[headerValue] == nil {
			groupedOps[headerValue] = make(map[string]interface{})
		}
		groupedOps[headerValue][originalName] = props
	}

	for _, headerValue := range m.orderedHeaderValues(resourceType, operationType, groupedOps) {
		ops := groupedOps[headerValue]
		headers := map[string]string{config.HeaderSplitKey: headerValue}
		groupDiags := m.executeOperationsWithHeaders(ctx, resourceType, operationType, ops, headers, config)
		diagnostics = append(diagnostics, groupDiags...)
	}

	res.RecentOps = true
	res.RecentOpTime = time.Now()

	return diagnostics
}

func (m *Manager) orderedHeaderValues(resourceType, operationType string, groupedOps map[string]map[string]interface{}) []string {
	values := make([]string, 0, len(groupedOps))
	for value := range groupedOps {
		values = append(values, value)
	}
	sort.Strings(values)

	if resourceType != "acl" {
		return values
	}

	preferred := []string{"6", "4"}
	if operationType == "DELETE" {
		preferred[0], preferred[1] = preferred[1], preferred[0]
	}

	ordered := make([]string, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, value := range preferred {
		if _, exists := groupedOps[value]; exists {
			ordered = append(ordered, value)
			seen[value] = true
		}
	}
	for _, value := range values {
		if !seen[value] {
			ordered = append(ordered, value)
		}
	}

	return ordered
}

func (m *Manager) executeOperationsWithHeaders(ctx context.Context, resourceType, operationType string, operations map[string]interface{}, headers map[string]string, config ResourceConfig) diag.Diagnostics {
	return m.executeBulkOperation(ctx, BulkOperationConfig{
		ResourceType:  resourceType,
		OperationType: operationType,

		ExtractOperations: func() (map[string]interface{}, []string) {
			names := make([]string, 0, len(operations))
			for k := range operations {
				names = append(names, k)
			}
			return operations, names
		},

		CheckPreExistence: func(ctx context.Context, resourceNames []string, originalOperations map[string]interface{}) ([]string, map[string]interface{}, error) {
			if operationType != "PUT" || config.HeaderGetFunc == nil {
				return nil, nil, nil
			}

			checker := ResourceExistenceCheck{
				ResourceType:  resourceType,
				OperationType: "PUT",
				FetchResources: func(ctx context.Context) (map[string]interface{}, error) {
					apiCtx, cancel := context.WithTimeout(context.Background(), OperationTimeout)
					defer cancel()

					resp, err := config.HeaderGetFunc(m.client, apiCtx, headers)
					if err != nil {
						return nil, err
					}
					defer resp.Body.Close()

					var result map[string]interface{}
					if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
						return nil, err
					}

					if config.HeaderResponseExtractor != nil {
						return config.HeaderResponseExtractor(result, headers)
					}

					return result, nil
				},
			}

			filteredNames, err := m.FilterPreExistingResources(ctx, resourceNames, checker)
			if err != nil {
				return resourceNames, nil, err
			}

			filteredOperations := make(map[string]interface{})
			for _, name := range filteredNames {
				if val, ok := originalOperations[name]; ok {
					filteredOperations[name] = val
				}
			}

			return filteredNames, filteredOperations, nil
		},

		PrepareRequest: func(filteredData map[string]interface{}) interface{} {
			if operationType == "DELETE" {
				names := make([]string, 0, len(filteredData))
				for name := range filteredData {
					names = append(names, name)
				}
				return names
			}
			return m.createRequestPreparer(config, operationType)(filteredData)
		},

		PrepareRequestWithError: func(filteredData map[string]interface{}) (interface{}, error) {
			if operationType == "DELETE" {
				names := make([]string, 0, len(filteredData))
				for name := range filteredData {
					names = append(names, name)
				}
				return names, nil
			}
			if preparer := m.createRequestPreparerWithError(config, operationType); preparer != nil {
				return preparer(filteredData)
			}
			return m.createRequestPreparer(config, operationType)(filteredData), nil
		},

		ExecuteRequest: func(ctx context.Context, request interface{}) (*http.Response, error) {
			switch operationType {
			case "PUT":
				if config.HeaderPutFunc != nil {
					return config.HeaderPutFunc(m.client, ctx, request, headers)
				}
			case "PATCH":
				if config.HeaderPatchFunc != nil {
					return config.HeaderPatchFunc(m.client, ctx, request, headers)
				}
			case "DELETE":
				if config.HeaderDeleteFunc != nil {
					return config.HeaderDeleteFunc(m.client, ctx, request.([]string), headers)
				}
			}
			return nil, fmt.Errorf("unsupported operation type for header-aware resource: %s", operationType)
		},

		ProcessResponse: m.createHeaderAwareResponseProcessor(config, operationType, headers),

		UpdateRecentOps: func() {

		},
	})
}
