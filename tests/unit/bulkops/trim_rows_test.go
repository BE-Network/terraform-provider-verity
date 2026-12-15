package bulkops_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"terraform-provider-verity/internal/bulkops"
	"terraform-provider-verity/internal/transport"
)

func TestDefaultRowsAreTrimmedOnlyFromNewObjects(t *testing.T) {
	t.Parallel()
	const write, trim, later = "PUT /ipv6prefixlists", "PATCH /ipv6prefixlists", "PUT /tenants"
	for name, tc := range map[string]struct {
		before      string
		beforeCode  int
		trimCode    int
		defaultRows bool
		want        []string
	}{
		"empty collection":           {`{}`, 200, 200, true, []string{write, trim, later}},
		"other objects exist":        {`{"ipv6_prefix_list": {"other": {}}}`, 200, 200, true, []string{write, trim, later}},
		"no default rows":            {`{}`, 200, 200, false, []string{write, later}},
		"rejected trim":              {`{}`, 200, 400, true, []string{write, trim, later}},
		"object exists":              {`{"ipv6_prefix_list": {"new": {"lists": [{"index": 1}]}}}`, 200, 200, true, []string{later}},
		"existence check failed":     {`{"message": "unavailable"}`, 400, 200, true, []string{write, later}},
		"existence check unreadable": {`{"message": "unexpected"}`, 200, 200, true, []string{write, later}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var mu sync.Mutex
			var writes []string
			created, trimmed := false, false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.ReadAll(r.Body)
				mu.Lock()
				defer mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				key := r.Method + " " + r.URL.Path
				switch {
				case r.Method != http.MethodGet:
					writes = append(writes, key)
					created = created || key == write
					if key == trim {
						if tc.trimCode != 200 {
							w.WriteHeader(tc.trimCode)
						}
						trimmed = tc.trimCode == 200
					}
					w.Write([]byte(`{}`))
				case r.URL.Path != "/ipv6prefixlists":
					w.Write([]byte(`{}`))
				case !created:
					w.WriteHeader(tc.beforeCode)
					w.Write([]byte(tc.before))
				default:
					rows := "[]"
					if tc.defaultRows && !trimmed {
						rows = `[{"index": 1}]`
					}
					fmt.Fprintf(w, `{"ipv6_prefix_list": {"new": {"enable": true, "lists": %s}}}`, rows)
				}
			}))
			t.Cleanup(server.Close)

			mgr := newDatacenterManager(server)
			removal := prefixListValue(t, transport.WireObject{"lists": transport.List([]transport.WireValue{
				transport.Object(transport.WireObject{"index": transport.Int64(1)}),
			})})
			options := &bulkops.ResourceOperationOptions{TrimCreated: func(current map[string]interface{}) (interface{}, error) {
				if rows, _ := current["lists"].([]interface{}); len(rows) > 0 {
					return removal, nil
				}
				return nil, nil
			}}
			ctx := context.Background()
			var queued, done sync.WaitGroup
			results := make([]bool, 2)
			create := func(at int, resourceType, name string, value interface{}, options *bulkops.ResourceOperationOptions) {
				queued.Add(1)
				done.Add(1)
				go func() {
					defer done.Done()
					var diags diag.Diagnostics
					results[at] = bulkops.ExecuteResourceOperationWithOptions(ctx, mgr, queued.Done, "create", resourceType, name, value, &diags, options)
				}()
			}
			create(0, "ipv6_prefix_list", "new", prefixListValue(t, transport.WireObject{"enable": transport.Bool(true)}), options)
			create(1, "tenant", "later", zeroPutValue("tenant"), nil)
			queued.Wait()
			mgr.ExecuteAllPendingOperations(ctx)
			done.Wait()

			mu.Lock()
			defer mu.Unlock()
			if got, want := strings.Join(writes, ", "), strings.Join(tc.want, ", "); got != want {
				t.Errorf("writes = %s\nwant     %s", got, want)
			}
			if !results[0] || !results[1] {
				t.Errorf("results = %v, want leftover default rows never to stop the run", results)
			}
		})
	}
}
