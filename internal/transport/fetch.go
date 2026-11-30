package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"

	"github.com/hashicorp/terraform-plugin-log/tflog"

	"terraform-provider-verity/openapi"
)

func FetchCollection(ctx context.Context, client *openapi.APIClient, label, endpointPath string, fixedHeaders map[string]string, collectionKey string) (map[string]interface{}, error) {
	decoded, err := fetchDecoded(ctx, client, label, endpointPath, fixedHeaders)
	if err != nil {
		return nil, err
	}
	collection, ok := decoded[collectionKey].(map[string]interface{})
	if !ok {
		if _, present := decoded[collectionKey]; !present {
			return map[string]interface{}{}, nil
		}
		return nil, fmt.Errorf("%s response key %q is not an object", label, collectionKey)
	}
	return collection, nil
}

const maxErrorBody = 1 << 20

type HTTPStatusError struct {
	Label      string
	StatusCode int
	Status     string
	body       []byte
}

func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("error reading %s: unexpected status %s", e.Label, e.Status)
}

func (e *HTTPStatusError) Body() []byte { return e.body }

func (e *HTTPStatusError) HTTPStatusCode() int { return e.StatusCode }

var ErrMalformedCollection = errors.New("malformed collection response")

func FetchCollectionStrict(ctx context.Context, client *openapi.APIClient, label, endpointPath string, fixedHeaders map[string]string, collectionKey string) (map[string]interface{}, error) {
	decoded, err := fetchDecoded(ctx, client, label, endpointPath, fixedHeaders)
	if err != nil {
		return nil, err
	}
	raw, present := decoded[collectionKey]
	if !present {
		return nil, fmt.Errorf("%w: %s response has no %q collection", ErrMalformedCollection, label, collectionKey)
	}
	collection, ok := raw.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("%w: %s response key %q is not an object", ErrMalformedCollection, label, collectionKey)
	}
	return collection, nil
}

func fetchDecoded(ctx context.Context, client *openapi.APIClient, label, endpointPath string, fixedHeaders map[string]string) (map[string]interface{}, error) {
	config := client.GetConfig()
	base, err := config.ServerURLWithContext(ctx, "")
	if err != nil {
		return nil, fmt.Errorf("resolve server URL: %w", err)
	}
	endpoint := strings.TrimSuffix(base, "/") + endpointPath

	if len(fixedHeaders) != 0 {
		query := url.Values{}
		for name, value := range fixedHeaders {
			query.Set(name, value)
		}
		endpoint += "?" + query.Encode()
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("build request for %s: %w", endpoint, err)
	}
	request.Header.Set("Accept", "application/json")
	for name, value := range config.DefaultHeader {
		request.Header.Set(name, value)
	}

	tflog.Debug(ctx, fmt.Sprintf("Generic API request for %s: %s %s", label, request.Method, request.URL.EscapedPath()))
	response, err := config.HTTPClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("error reading %s: %w", label, err)
	}
	defer response.Body.Close()
	if config.Debug {
		debugResponse := *response
		debugResponse.Header = response.Header.Clone()
		if debugResponse.Header.Get("Set-Cookie") != "" {
			debugResponse.Header.Set("Set-Cookie", "[REDACTED]")
		}
		dump, err := httputil.DumpResponse(&debugResponse, true)
		response.Body = debugResponse.Body
		if err != nil {
			return nil, fmt.Errorf("dump %s response: %w", label, err)
		}
		log.Printf("\n%s\n", string(dump))
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(response.Body, maxErrorBody))
		return nil, &HTTPStatusError{Label: label, StatusCode: response.StatusCode, Status: response.Status, body: body}
	}

	var decoded map[string]interface{}
	if err := json.NewDecoder(response.Body).Decode(&decoded); err != nil {
		return nil, fmt.Errorf("failed to decode %s response: %w", label, err)
	}
	return decoded, nil
}
