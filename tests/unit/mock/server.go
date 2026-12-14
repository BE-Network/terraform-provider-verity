package mock

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"

	"terraform-provider-verity/internal/utils"
)

type CapturedRequest struct {
	Method      string
	Path        string
	QueryParams map[string][]string
	Body        map[string]interface{}
	RawBody     []byte
}

type MockServer struct {
	Server            *httptest.Server
	mu                sync.Mutex
	requests          []CapturedRequest
	getResponses      map[string][]byte
	resourceState     map[string]map[string]map[string]interface{}
	postPutEnrichment map[string]map[string]map[string]map[string]interface{}
	postGetOmissions  map[string]map[string]map[string]postGetOmission
	secretMasks       map[string]map[string]string
	predefined        map[string]predefinedObjects
	testLogger        testing.TB
	versionResponse   []byte
	failures          map[string]*requestFailure
	references        map[string]referenceCheck
	defaultRows       map[string]map[string]int
}

func (ms *MockServer) SetDefaultRows(path, field string, count int) {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if ms.defaultRows == nil {
		ms.defaultRows = make(map[string]map[string]int)
	}
	if ms.defaultRows[path] == nil {
		ms.defaultRows[path] = make(map[string]int)
	}
	ms.defaultRows[path][field] = count
}

func createdRows(submitted []interface{}, defaults int) []interface{} {
	rows := append([]interface{}(nil), submitted...)
	if len(rows) > defaults {
		rows[0] = rows[defaults]
		if defaults > 0 {
			rows = append(rows[:defaults], rows[defaults+1:]...)
		}
	}
	for len(rows) < defaults {
		rows = append(rows, map[string]interface{}{"enable": false})
	}
	for position, row := range rows {
		if object, ok := row.(map[string]interface{}); ok {
			renumbered := maps.Clone(object)
			renumbered["index"] = float64(position + 1)
			rows[position] = renumbered
		}
	}
	return rows
}

type requestFailure struct {
	remaining int
	message   string
}

type referenceCheck struct {
	wrapperKey       string
	field            string
	targetPath       string
	targetWrapperKey string
}

func (ms *MockServer) FailRequests(method, path string, count int, message string) {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if ms.failures == nil {
		ms.failures = make(map[string]*requestFailure)
	}
	ms.failures[method+" "+path] = &requestFailure{remaining: count, message: message}
}

func (ms *MockServer) SetReferenceCheck(path, wrapperKey, field, targetPath, targetWrapperKey string) {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if ms.references == nil {
		ms.references = make(map[string]referenceCheck)
	}
	ms.references[path] = referenceCheck{wrapperKey: wrapperKey, field: field, targetPath: targetPath, targetWrapperKey: targetWrapperKey}
}

func (ms *MockServer) injectedFailure(method, path string) string {
	failure, ok := ms.failures[method+" "+path]
	if !ok || failure.remaining <= 0 {
		return ""
	}
	failure.remaining--
	message, _ := json.Marshal(failure.message)
	return `{"status": "failed", "message": ` + string(message) + `}`
}

func (ms *MockServer) unresolvedReference(path string, body map[string]interface{}) string {
	check, ok := ms.references[path]
	if !ok {
		return ""
	}
	objects, _ := body[check.wrapperKey].(map[string]interface{})
	if len(objects) == 0 {
		return ""
	}
	var targets map[string]interface{}
	json.Unmarshal(ms.buildGetResponse(check.targetPath, nil), &targets)
	existing, _ := targets[check.targetWrapperKey].(map[string]interface{})
	names := make([]string, 0, len(objects))
	for name := range objects {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		fields, _ := objects[name].(map[string]interface{})
		target, _ := fields[check.field].(string)
		if target == "" {
			continue
		}
		if _, found := existing[target]; !found {
			message, _ := json.Marshal(fmt.Sprintf("Cannot resolve object reference: %s %q is missing from the database or import payload, but is referenced by %s %q", check.targetWrapperKey, target, check.wrapperKey, name))
			return `{"status": "failed", "message": ` + string(message) + `}`
		}
	}
	return ""
}

type postGetOmission struct {
	fields    []string
	remaining int
}

func (ms *MockServer) SetPostGetOmissions(path, wrapperKey, resourceName string, fields []string, responseCount int) {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if ms.postGetOmissions == nil {
		ms.postGetOmissions = make(map[string]map[string]map[string]postGetOmission)
	}
	if ms.postGetOmissions[path] == nil {
		ms.postGetOmissions[path] = make(map[string]map[string]postGetOmission)
	}
	if ms.postGetOmissions[path][wrapperKey] == nil {
		ms.postGetOmissions[path][wrapperKey] = make(map[string]postGetOmission)
	}
	ms.postGetOmissions[path][wrapperKey][resourceName] = postGetOmission{fields: append([]string(nil), fields...), remaining: responseCount}
}

const MaskedSecretPlaceholder = "this field has been set"

func (ms *MockServer) SetSecretMasking(path string, fields map[string]string) {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if ms.secretMasks == nil {
		ms.secretMasks = make(map[string]map[string]string)
	}
	ms.secretMasks[path] = fields
}

type predefinedObjects struct {
	param   string
	apiType string
	names   map[string]bool
}

func (ms *MockServer) SetPredefinedObjects(path, deleteParam, apiType string, names ...string) {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if ms.predefined == nil {
		ms.predefined = make(map[string]predefinedObjects)
	}
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	ms.predefined[path] = predefinedObjects{param: deleteParam, apiType: apiType, names: set}
}

func (ms *MockServer) predefinedRejection(path string, queryParams map[string][]string) string {
	objects, ok := ms.predefined[path]
	if !ok {
		return ""
	}
	var entries []string
	for _, name := range queryParams[objects.param] {
		if objects.names[name] {
			entries = append(entries, objects.apiType+"|"+name+"|")
		}
	}
	if len(entries) == 0 {
		return ""
	}
	message, _ := json.Marshal("Object(s) could not be deleted as they are predefined objects:</br>" + strings.Join(entries, "</br>"))
	return `{"status": "failed", "message": ` + string(message) + `}`
}

func NewMockServer(mode string) *MockServer {
	ms := &MockServer{
		getResponses:  make(map[string][]byte),
		resourceState: make(map[string]map[string]map[string]interface{}),
	}

	datacenter := mode == "datacenter"
	ms.versionResponse = []byte(fmt.Sprintf(
		`{"version":%q,"datacenter":%t}`, utils.GetSupportedAPIVersionString(), datacenter,
	))

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ms.handleRequest(w, r)
	})

	ms.Server = httptest.NewServer(handler)
	return ms
}

func (ms *MockServer) LoadResponsesFromDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("failed to read response directory %s: %w", dir, err)
	}

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}

		name := strings.TrimSuffix(entry.Name(), ".json")
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return fmt.Errorf("failed to read %s: %w", entry.Name(), err)
		}

		apiPath := "/api/" + name

		if name == "acls_ipv4" || name == "acls_ipv6" {
			apiPath = "/api/acls"
		}
		ms.getResponses[apiPath+":"+name] = data
		ms.getResponses[apiPath] = data
	}
	return nil
}

func (ms *MockServer) SetGetResponse(path string, data []byte) {
	ms.getResponses[path] = data
}

func (ms *MockServer) SetPostPutEnrichment(path, wrapperKey, resourceName string, fields map[string]interface{}) {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if ms.postPutEnrichment == nil {
		ms.postPutEnrichment = make(map[string]map[string]map[string]map[string]interface{})
	}
	if ms.postPutEnrichment[path] == nil {
		ms.postPutEnrichment[path] = make(map[string]map[string]map[string]interface{})
	}
	if ms.postPutEnrichment[path][wrapperKey] == nil {
		ms.postPutEnrichment[path][wrapperKey] = make(map[string]map[string]interface{})
	}
	ms.postPutEnrichment[path][wrapperKey][resourceName] = fields
}

func (ms *MockServer) ChangeOutsideTerraform(path, wrapperKey, resourceName string, fields map[string]interface{}) bool {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	existing, ok := ms.resourceState[path][wrapperKey][resourceName].(map[string]interface{})
	if !ok {
		return false
	}
	for key, value := range fields {
		existing[key] = value
	}
	return true
}

func (ms *MockServer) GetRequests() []CapturedRequest {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	result := make([]CapturedRequest, len(ms.requests))
	copy(result, ms.requests)
	return result
}

func (ms *MockServer) GetRequestsByMethod(method string) []CapturedRequest {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	var result []CapturedRequest
	for _, req := range ms.requests {
		if req.Method == method {
			result = append(result, req)
		}
	}
	return result
}

func (ms *MockServer) GetRequestsByMethodAndPath(method, path string) []CapturedRequest {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	var result []CapturedRequest
	for _, req := range ms.requests {
		if req.Method == method && req.Path == path {
			result = append(result, req)
		}
	}
	return result
}

func (ms *MockServer) Reset() {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	ms.requests = nil
}

func (ms *MockServer) ResetAll() {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	ms.requests = nil
	ms.resourceState = make(map[string]map[string]map[string]interface{})
}

func (ms *MockServer) SetTestLogger(t testing.TB) {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	ms.testLogger = t
}

func (ms *MockServer) Close() {
	ms.Server.Close()
}

func (ms *MockServer) URL() string {
	return ms.Server.URL
}

func (ms *MockServer) handleRequest(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/auth" && r.Method == http.MethodPost {
		io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"token":"mock-test-token"}`))
		return
	}

	if r.URL.Path == "/api/version" && r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write(ms.versionResponse)
		return
	}

	captured := CapturedRequest{
		Method:      r.Method,
		Path:        r.URL.Path,
		QueryParams: r.URL.Query(),
	}

	if r.Method == http.MethodPut || r.Method == http.MethodPatch {
		body, err := io.ReadAll(r.Body)
		if err == nil && len(body) > 0 {
			captured.RawBody = body
			var decoded map[string]interface{}
			if json.Unmarshal(body, &decoded) == nil {
				captured.Body = decoded
			}
		}
	}

	ms.mu.Lock()
	ms.requests = append(ms.requests, captured)

	if ms.testLogger != nil {
		switch r.Method {
		case http.MethodPut, http.MethodPatch:
			if captured.Body != nil {
				formatted, _ := json.MarshalIndent(captured.Body, "  ", "  ")
				ms.testLogger.Logf("[MOCK] %s %s\n  %s", r.Method, r.URL.Path, formatted)
			}
		case http.MethodDelete:
			ms.testLogger.Logf("[MOCK] DELETE %s?%s", r.URL.Path, r.URL.RawQuery)
		}
	}

	queryParams := r.URL.Query()
	rejection := ms.injectedFailure(r.Method, r.URL.Path)
	if rejection == "" && r.Method == http.MethodPut && captured.Body != nil {
		rejection = ms.unresolvedReference(r.URL.Path, captured.Body)
	}
	if rejection != "" {
		ms.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(rejection))
		return
	}
	if r.Method == http.MethodDelete {
		if rejection := ms.predefinedRejection(r.URL.Path, queryParams); rejection != "" {
			ms.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(rejection))
			return
		}
	}
	if r.Method == http.MethodPut && captured.Body != nil {
		ms.applyPutState(r.URL.Path, captured.Body, queryParams)
	} else if r.Method == http.MethodPatch && captured.Body != nil {
		if body, ok := deepCopy(captured.Body).(map[string]interface{}); ok {
			ms.applyPatchState(r.URL.Path, body, queryParams)
		}
	} else if r.Method == http.MethodDelete {
		ms.applyDeleteState(r.URL.Path, queryParams)
	}
	ms.mu.Unlock()

	if r.Method == http.MethodGet {
		ms.mu.Lock()
		response := ms.buildGetResponse(r.URL.Path, r.URL.Query())
		ms.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write(response)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if captured.RawBody != nil {
		w.Write(captured.RawBody)
	} else {
		w.Write([]byte(`{"status":"success"}`))
	}
}

func (ms *MockServer) applyPutState(path string, body map[string]interface{}, queryParams map[string][]string) {
	for wrapperKey, wrapper := range body {
		resources, ok := wrapper.(map[string]interface{})
		if !ok {
			continue
		}
		if ms.resourceState[path] == nil {
			ms.resourceState[path] = make(map[string]map[string]interface{})
		}
		if ms.resourceState[path][wrapperKey] == nil {
			ms.resourceState[path][wrapperKey] = make(map[string]interface{})
		}
		for resourceName, data := range resources {
			ms.resourceState[path][wrapperKey][resourceName] = deepCopy(data)
			if object, ok := ms.resourceState[path][wrapperKey][resourceName].(map[string]interface{}); ok {
				for field, count := range ms.defaultRows[path] {
					submitted, _ := object[field].([]interface{})
					object[field] = createdRows(submitted, count)
				}
			}
			if path == "/api/portacls" || path == "/api/policybasedroutingacl" {
				if object, ok := ms.resourceState[path][wrapperKey][resourceName].(map[string]interface{}); ok {
					for _, field := range []string{"ipv4_access_list", "ipv6_access_list"} {
						if entries, ok := object[field].([]interface{}); ok {
							object[field] = mergeIndexedArray(nil, entries)
						}
					}
				}
			}
		}

		if path == "/api/acls" && wrapperKey == "ip_filter" {
			versionKey := aclVersionKey(queryParams)
			if ms.resourceState[path][versionKey] == nil {
				ms.resourceState[path][versionKey] = make(map[string]interface{})
			}
			for resourceName, data := range resources {
				ms.resourceState[path][versionKey][resourceName] = deepCopy(data)
			}
		}
	}

	if ms.postPutEnrichment != nil {
		if pathEnrich, ok := ms.postPutEnrichment[path]; ok {
			for wk, resources := range pathEnrich {
				if ms.resourceState[path] != nil && ms.resourceState[path][wk] != nil {
					for rn, enrichFields := range resources {
						if existing, ok := ms.resourceState[path][wk][rn].(map[string]interface{}); ok {
							for k, v := range enrichFields {
								existing[k] = v
							}
						}
					}
				}
			}
		}
	}
}

func (ms *MockServer) applyPatchState(path string, body map[string]interface{}, queryParams map[string][]string) {
	for wrapperKey, wrapper := range body {
		resources, ok := wrapper.(map[string]interface{})
		if !ok {
			continue
		}

		keysToMerge := []string{wrapperKey}
		if path == "/api/acls" && wrapperKey == "ip_filter" {
			keysToMerge = append(keysToMerge, aclVersionKey(queryParams))
		}

		for resourceName, patchData := range resources {
			patchFields, ok := patchData.(map[string]interface{})
			if !ok {
				continue
			}
			for _, key := range keysToMerge {

				if ms.resourceState[path] == nil || ms.resourceState[path][key] == nil {
					base, seeded := ms.baseObject(path, key, resourceName)
					if !seeded {
						ms.applyPutState(path, body, queryParams)
						return
					}
					if ms.resourceState[path] == nil {
						ms.resourceState[path] = make(map[string]map[string]interface{})
					}
					ms.resourceState[path][key] = map[string]interface{}{resourceName: base}
				}
				existing, ok := ms.resourceState[path][key][resourceName].(map[string]interface{})
				if !ok {
					existing, ok = ms.baseObject(path, key, resourceName)
					if !ok {
						existing = make(map[string]interface{})
					}
				}

				for k, v := range patchFields {
					if patchArr, ok := v.([]interface{}); ok && isIndexedArray(patchArr) {
						existingArr, _ := existing[k].([]interface{})
						existing[k] = mergeIndexedArray(existingArr, patchArr)
						continue
					}

					if patchObject, ok := v.(map[string]interface{}); ok {
						if existingObject, ok := existing[k].(map[string]interface{}); ok {
							merged := make(map[string]interface{}, len(existingObject)+len(patchObject))
							for member, value := range existingObject {
								merged[member] = value
							}
							for member, value := range patchObject {

								if patchArr, ok := value.([]interface{}); ok && isIndexedArray(patchArr) {
									existingArr, _ := existingObject[member].([]interface{})
									merged[member] = mergeIndexedArray(existingArr, patchArr)
									continue
								}
								merged[member] = value
							}
							existing[k] = merged
							continue
						}
					}
					existing[k] = v
				}
				ms.resourceState[path][key][resourceName] = existing
			}
		}
	}
}

func (ms *MockServer) baseObject(path, wrapperKey, resourceName string) (map[string]interface{}, bool) {
	data, ok := ms.getResponses[path]
	if !ok {
		return nil, false
	}
	var decoded map[string]interface{}
	if json.Unmarshal(data, &decoded) != nil {
		return nil, false
	}
	objects, _ := decoded[wrapperKey].(map[string]interface{})
	object, ok := objects[resourceName].(map[string]interface{})
	if !ok {
		return nil, false
	}
	copied, _ := deepCopy(object).(map[string]interface{})
	return copied, copied != nil
}

func isIndexedArray(arr []interface{}) bool {
	if len(arr) == 0 {
		return false
	}
	if m, ok := arr[0].(map[string]interface{}); ok {
		_, hasIndex := m["index"]
		return hasIndex
	}
	return false
}

func mergeIndexedArray(existing, patch []interface{}) []interface{} {
	indexMap := make(map[float64]map[string]interface{})
	for _, item := range existing {
		if m, ok := item.(map[string]interface{}); ok {
			if idx, ok := m["index"].(float64); ok {
				indexMap[idx] = m
			}
		}
	}

	for _, item := range patch {
		m, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		idx, ok := m["index"].(float64)
		if !ok {
			continue
		}

		existingItem, exists := indexMap[idx]
		if len(m) == 1 && exists {

			delete(indexMap, idx)
		} else if len(m) == 1 && idx != 0 {

			indexMap[idx] = m
		} else if exists {

			for k, v := range m {
				existingItem[k] = v
			}
		} else if idx == 0 {

			next := float64(1)
			for {
				if _, taken := indexMap[next]; !taken {
					break
				}
				next++
			}
			assigned := maps.Clone(m)
			assigned["index"] = next
			indexMap[next] = assigned
		} else {

			indexMap[idx] = m
		}
	}

	indices := make([]float64, 0, len(indexMap))
	for idx := range indexMap {
		indices = append(indices, idx)
	}
	sort.Slice(indices, func(i, j int) bool { return indices[i] < indices[j] })

	result := make([]interface{}, 0, len(indices))
	for _, idx := range indices {
		result = append(result, indexMap[idx])
	}
	return result
}

func (ms *MockServer) applyDeleteState(path string, queryParams map[string][]string) {
	pathState, exists := ms.resourceState[path]
	if !exists {
		return
	}

	for _, names := range queryParams {
		for _, name := range names {
			for wrapperKey := range pathState {
				delete(pathState[wrapperKey], name)
			}
		}
	}
}

func (ms *MockServer) buildGetResponse(path string, queryParams map[string][]string) []byte {
	var baseResponse map[string]interface{}

	if path == "/api/acls" {
		if versions, ok := queryParams["ip_version"]; ok && len(versions) > 0 {
			var key string
			switch versions[0] {
			case "4":
				key = path + ":acls_ipv4"
			case "6":
				key = path + ":acls_ipv6"
			}
			if key != "" {
				if data, ok := ms.getResponses[key]; ok {
					json.Unmarshal(data, &baseResponse)
				}
			}
		}
	}

	if baseResponse == nil {
		if data, ok := ms.getResponses[path]; ok {
			json.Unmarshal(data, &baseResponse)
		}
	}
	if baseResponse == nil {
		baseResponse = make(map[string]interface{})
	}

	if pathState, exists := ms.resourceState[path]; exists {
		for wrapperKey, resources := range pathState {
			existing, ok := baseResponse[wrapperKey].(map[string]interface{})
			if !ok {
				existing = make(map[string]interface{})
			}
			for name, data := range resources {

				if existingResource, ok := existing[name].(map[string]interface{}); ok {
					if newFields, ok := data.(map[string]interface{}); ok {
						for k, v := range newFields {
							existingResource[k] = v
						}
						existing[name] = existingResource
					} else {
						existing[name] = data
					}
				} else {
					existing[name] = data
				}
			}
			baseResponse[wrapperKey] = existing
		}
	}
	baseResponse = deepCopy(baseResponse).(map[string]interface{})
	if pathOmissions := ms.postGetOmissions[path]; pathOmissions != nil {
		for wrapperKey, resources := range pathOmissions {
			wrapper, _ := baseResponse[wrapperKey].(map[string]interface{})
			for resourceName, omission := range resources {
				if omission.remaining == 0 {
					continue
				}
				if resource, ok := wrapper[resourceName].(map[string]interface{}); ok {
					for _, field := range omission.fields {
						delete(resource, field)
					}
				}
				omission.remaining--
				resources[resourceName] = omission
			}
		}
	}

	if masks := ms.secretMasks[path]; masks != nil {
		for _, wrapper := range baseResponse {
			resources, ok := wrapper.(map[string]interface{})
			if !ok {
				continue
			}
			for _, data := range resources {
				resource, ok := data.(map[string]interface{})
				if !ok {
					continue
				}
				for field, kind := range masks {
					value, present := resource[field]
					switch {
					case kind == "write_only":
						resource[field] = ""
					case kind == "masked" && present && value != nil && value != "":
						resource[field] = MaskedSecretPlaceholder
					}
				}
			}
		}
	}

	result, err := json.Marshal(baseResponse)
	if err != nil {
		return []byte(`{}`)
	}
	return result
}

func TestdataDir() string {
	_, filename, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(filename), "..", "testdata")
}

func aclVersionKey(queryParams map[string][]string) string {
	if versions, ok := queryParams["ip_version"]; ok && len(versions) > 0 && versions[0] == "6" {
		return "ipv6_filter"
	}
	return "ipv4_filter"
}

func (ms *MockServer) GetOrderedPaths(method string) []string {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	seen := make(map[string]bool)
	var result []string
	for _, req := range ms.requests {
		if req.Method == method && !seen[req.Path] {
			seen[req.Path] = true
			result = append(result, req.Path)
		}
	}
	return result
}

func deepCopy(v interface{}) interface{} {
	data, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var result interface{}
	if err := json.Unmarshal(data, &result); err != nil {
		return v
	}
	return result
}
