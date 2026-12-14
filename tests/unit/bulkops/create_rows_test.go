package bulkops_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"terraform-provider-verity/internal/bulkops"
	"terraform-provider-verity/internal/transport"
)

func prefixListValue(t *testing.T, object transport.WireObject) interface{} {
	t.Helper()
	value, err := transport.GeneratedAdapters["verity_ipv6_prefix_list"].ResourceValue(object)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

type rowsAPI struct {
	existing    string
	patchStatus int
	hiddenReads int
	failReads   bool
}

type rowsRun struct {
	ok      map[string]bool
	detail  map[string]string
	options *bulkops.ResourceOperationOptions
	diags   diag.Diagnostics
	writes  []recordedRequest
	mgr     *bulkops.Manager
}

func (r rowsRun) keys() string {
	var keys []string
	for _, write := range r.writes {
		keys = append(keys, write.key)
	}
	return strings.Join(keys, ", ")
}

func runCreates(t *testing.T, api rowsAPI) rowsRun {
	t.Helper()
	run := rowsRun{ok: map[string]bool{}, detail: map[string]string{}}
	var mu sync.Mutex
	created, patched := false, false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			lists := `{"plain": {"enable": true}, "rows": {"enable": true, "lists": [{"index": 1, "permit_deny": "permit", "enable": false}, {"index": 2, "permit_deny": "deny", "enable": false}]}}`
			switch {
			case r.URL.Path != "/ipv6prefixlists":
				w.Write([]byte(`{}`))
				return
			case patched && api.failReads:
				w.WriteHeader(http.StatusBadRequest)
				w.Write([]byte(`{"message": "read unavailable"}`))
				return
			case !created:
				lists = `{}`
				if api.existing != "" {
					lists = api.existing
				}
			case !patched || api.hiddenReads > 0:
				if patched {
					api.hiddenReads--
				}
				lists = `{"plain": {"enable": true}, "rows": {"enable": true, "lists": [{"index": 1, "permit_deny": "deny", "enable": false}]}}`
			}
			fmt.Fprintf(w, `{"ipv6_prefix_list": %s}`, lists)
			return
		}
		run.writes = append(run.writes, recordedRequest{key: r.Method + " " + r.URL.Path, body: string(raw)})
		if r.Method == http.MethodPatch {
			if api.patchStatus != 0 {
				w.WriteHeader(api.patchStatus)
				w.Write([]byte(`{"status": "failed", "message": "row rejected"}`))
				return
			}
			patched = true
		} else if r.URL.Path == "/ipv6prefixlists" {
			created = true
		}
		w.Write([]byte(`{}`))
	}))
	t.Cleanup(server.Close)

	run.mgr = newDatacenterManager(server)
	ctx := context.Background()
	base := prefixListValue(t, transport.WireObject{"enable": transport.Bool(true)})
	run.options = &bulkops.ResourceOperationOptions{CreateRows: prefixListValue(t, transport.WireObject{"lists": transport.List([]transport.WireValue{
		transport.Object(transport.WireObject{"index": transport.Int64(1), "permit_deny": transport.String("permit")}),
		transport.Object(transport.WireObject{"index": transport.Int64(2), "permit_deny": transport.String("deny")}),
	})})}

	var queued, done sync.WaitGroup
	create := func(resourceType, name string, value interface{}, options *bulkops.ResourceOperationOptions) {
		queued.Add(1)
		done.Add(1)
		go func() {
			defer done.Done()
			var diags diag.Diagnostics
			ok := bulkops.ExecuteResourceOperationWithOptions(ctx, run.mgr, queued.Done, "create", resourceType, name, value, &diags, options)
			mu.Lock()
			defer mu.Unlock()
			run.ok[name] = ok
			if diags.HasError() {
				run.detail[name] = diags[0].Detail()
			}
		}()
	}
	create("ipv6_prefix_list", "plain", base, nil)
	create("ipv6_prefix_list", "rows", base, run.options)
	create("tenant", "later", zeroPutValue("tenant"), nil)
	queued.Wait()
	run.diags = run.mgr.ExecuteAllPendingOperations(ctx)

	finished := make(chan struct{})
	go func() { done.Wait(); close(finished) }()
	select {
	case <-finished:
	case <-time.After(20 * time.Second):
		t.Fatal("a create was never settled")
	}
	mu.Lock()
	defer mu.Unlock()
	return run
}

func namesIn(t *testing.T, request recordedRequest) map[string]map[string]interface{} {
	t.Helper()
	var body map[string]map[string]map[string]interface{}
	if err := json.Unmarshal([]byte(request.body), &body); err != nil {
		t.Fatal(err)
	}
	return body["ipv6_prefix_list"]
}

const (
	rowsCreated  = "PUT /ipv6prefixlists, PATCH /ipv6prefixlists"
	laterCreated = ", PUT /tenants"
)

func TestRowsFollowTheCreateInOnePatch(t *testing.T) {
	t.Parallel()
	run := runCreates(t, rowsAPI{})
	if run.diags.HasError() || !run.ok["plain"] || !run.ok["rows"] || !run.ok["later"] {
		t.Fatalf("creates failed: %v %v", run.diags, run.detail)
	}
	if got := run.keys(); got != rowsCreated+laterCreated {
		t.Fatalf("writes = %s", got)
	}
	if got := namesIn(t, run.writes[0]); len(got) != 2 || got["rows"]["lists"] != nil {
		t.Fatalf("PUT = %v, want both objects without rows", got)
	}
	if got := namesIn(t, run.writes[1]); len(got) != 1 || len(got["rows"]["lists"].([]interface{})) != 2 {
		t.Fatalf("PATCH = %v, want only the object with rows", got)
	}
}

func TestLaterTypesWaitUntilTheRowsAreShown(t *testing.T) {
	t.Parallel()
	run := runCreates(t, rowsAPI{hiddenReads: bulkops.PostOperationVerificationRetries})
	if run.diags.HasError() || !run.ok["rows"] || !run.ok["later"] {
		t.Fatalf("creates failed although the rows appeared: %v %v", run.diags, run.detail)
	}
	cached, _ := run.mgr.GetResourceResponse("ipv6_prefix_list", "rows")
	if rows, _ := cached["lists"].([]interface{}); len(rows) != 2 {
		t.Fatalf("cached rows = %v, want the read-back that shows both", cached["lists"])
	}
}

func TestIncompleteRowsStopTheRun(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		api    rowsAPI
		reason string
	}{
		"PATCH rejected":                {rowsAPI{patchStatus: http.StatusBadRequest}, "row rejected"},
		"PATCH accepted, rows missing":  {rowsAPI{hiddenReads: 1000}, "doesn't show all of them"},
		"PATCH accepted, reads failing": {rowsAPI{failReads: true}, "could not be confirmed"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run := runCreates(t, tc.api)
			if got := run.keys(); got != rowsCreated {
				t.Fatalf("writes = %s, want no later type", got)
			}
			if !run.diags.HasError() || run.ok["later"] {
				t.Fatal("the run continued with a type that may depend on the missing rows")
			}
			if !run.ok["plain"] {
				t.Errorf("the complete create was reported failed: %s", run.detail["plain"])
			}
			if run.ok["rows"] || !run.options.CreatedWithoutRows {
				t.Fatalf("ok = %v, CreatedWithoutRows = %v, want a failed create of an existing object", run.ok["rows"], run.options.CreatedWithoutRows)
			}
			if detail := run.detail["rows"]; !strings.Contains(detail, "the object was created") || !strings.Contains(detail, tc.reason) {
				t.Errorf("detail = %q, want it to say the object exists and %q", detail, tc.reason)
			}
		})
	}
}

func TestExistingObjectIsNeverPatched(t *testing.T) {
	t.Parallel()
	run := runCreates(t, rowsAPI{existing: `{"plain": {}, "rows": {"lists": [{"index": 1, "permit_deny": "deny"}]}}`})
	if got := run.keys(); got != "PUT /tenants" {
		t.Fatalf("writes = %s, want the existing prefix lists untouched", got)
	}
	if run.options.CreatedWithoutRows {
		t.Fatal("an object this run didn't create was reported as its own")
	}
}

func TestCancelledCreateReportsWhetherTheObjectExists(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		blocked string
		created bool
	}{
		"during the PUT":       {"PUT", false},
		"during the PATCH":     {"PATCH", true},
		"during the read-back": {"GET", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := newGate()
			var mu sync.Mutex
			var entered sync.Once
			patched := false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.ReadAll(r.Body)
				mu.Lock()
				if r.Method == http.MethodPatch {
					patched = true
				}
				block := r.Method == tc.blocked && (r.Method != http.MethodGet || patched)
				mu.Unlock()
				if block {
					entered.Do(func() { close(g.entered) })
					<-g.release
				}
				w.Header().Set("Content-Type", "application/json")
				w.Write([]byte(`{"ipv6_prefix_list": {}}`))
			}))
			t.Cleanup(func() { g.open(); server.Close() })

			mgr := newDatacenterManager(server)
			rows := prefixListValue(t, transport.WireObject{"lists": transport.List([]transport.WireValue{
				transport.Object(transport.WireObject{"index": transport.Int64(1)}),
				transport.Object(transport.WireObject{"index": transport.Int64(2)}),
			})})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			options := &bulkops.ResourceOperationOptions{CreateRows: rows}
			queued, finished := make(chan struct{}), make(chan diag.Diagnostics, 1)
			go func() {
				var diags diag.Diagnostics
				bulkops.ExecuteResourceOperationWithOptions(ctx, mgr, func() { close(queued) }, "create", "ipv6_prefix_list", "rows",
					prefixListValue(t, transport.WireObject{"enable": transport.Bool(true)}), &diags, options)
				finished <- diags
			}()
			<-queued
			ran := make(chan struct{})
			go func() { defer close(ran); mgr.ExecuteAllPendingOperations(context.Background()) }()
			g.waitEntered(t)
			cancel()

			select {
			case diags := <-finished:
				if !diags.HasError() {
					t.Fatal("the cancelled create was reported successful")
				}
				if options.CreatedWithoutRows != tc.created {
					t.Fatalf("CreatedWithoutRows = %v, want %v: %s", options.CreatedWithoutRows, tc.created, diags[0].Detail())
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the waiter never returned")
			}
			g.open()
			<-ran
		})
	}
}
