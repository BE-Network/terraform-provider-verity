package bulkops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"terraform-provider-verity/openapi"
)

type refMock struct {
	mu           sync.Mutex
	objects      map[string]bool
	refs         map[string][]DeleteBlocker
	static       map[string]bool
	unresolvedBy map[string]string
	predefined   map[string]bool
	requests     [][]string
	gates        map[int]chan struct{}
	entered      map[int]chan struct{}
	failRequest  map[int]string
	retriable    map[int]int
	getGate      chan struct{}
	afterDeleted func(names []string)
}

func newRefMock(names ...string) *refMock {
	m := &refMock{
		objects:      map[string]bool{},
		refs:         map[string][]DeleteBlocker{},
		static:       map[string]bool{},
		unresolvedBy: map[string]string{},
		predefined:   map[string]bool{},
		gates:        map[int]chan struct{}{},
		entered:      map[int]chan struct{}{},
		failRequest:  map[int]string{},
		retriable:    map[int]int{},
	}
	for _, name := range names {
		m.objects[name] = true
	}
	return m
}

func (m *refMock) referencedBy(target string, blockers ...DeleteBlocker) {
	m.refs[target] = append(m.refs[target], blockers...)
}

func (m *refMock) gate(request int) (entered, release chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gates[request] = make(chan struct{})
	m.entered[request] = make(chan struct{})
	return m.entered[request], m.gates[request]
}

func endpointRef(name string) DeleteBlocker { return DeleteBlocker{Type: "endpoint", Name: name} }

func (m *refMock) blockerExists(b DeleteBlocker) bool {
	if b.Type == "endpoint" {
		return m.objects[b.Name]
	}
	return true
}

func (m *refMock) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodGet {
		m.mu.Lock()
		gate := m.getGate
		m.mu.Unlock()
		if gate != nil {
			select {
			case <-gate:
			case <-r.Context().Done():
				return
			}
		}
		m.mu.Lock()
		objects := map[string]interface{}{}
		for name := range m.objects {
			objects[name] = map[string]interface{}{}
		}
		m.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]interface{}{"switchpoint": objects})
		return
	}
	names := r.URL.Query()["switchpoint_name"]
	sort.Strings(names)
	m.mu.Lock()
	m.requests = append(m.requests, names)
	number := len(m.requests)
	gate, entered := m.gates[number], m.entered[number]
	m.mu.Unlock()
	if gate != nil {
		close(entered)
		select {
		case <-gate:
		case <-r.Context().Done():
			return
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.Context().Err() != nil {
		return
	}
	if reply, failing := m.failRequest[number]; failing {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(reply))
		return
	}
	if count := m.retriable[number]; count > 0 {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"payload": "The system is currently being modified, please try again"}`))
		return
	}
	for _, name := range names {
		if m.static[name] {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintf(w, `{"status": "failed", "message": %q}`, fmt.Sprintf(`Cannot resolve object reference: endpoint "%s" is missing from the database or import payload, but is referenced by static_connections "Static Connections"`, name))
			return
		}
	}
	for _, name := range names {
		if blocker, held := m.unresolvedBy[name]; held && m.objects[blocker] {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintf(w, `{"status": "failed", "message": %q}`, fmt.Sprintf(`Cannot resolve object reference: endpoint "%s" is missing from the database or import payload, but is referenced by endpoint "%s"`, name, blocker))
			return
		}
	}
	var predefined, referenced []string
	for _, name := range names {
		if m.predefined[name] {
			predefined = append(predefined, "endpoint|"+name+"|")
			continue
		}
		var by []string
		for _, b := range m.refs[name] {
			if m.blockerExists(b) {
				by = append(by, b.Type+"|"+b.Name+"|")
			}
		}
		if len(by) > 0 {
			referenced = append(referenced, "endpoint|"+name+"| could not be deleted as it was referenced by "+strings.Join(by, " and "))
		}
	}
	if len(predefined)+len(referenced) > 0 {
		var parts []string
		if len(referenced) > 0 {
			parts = append(parts, "Object(s) could not be deleted as they are referenced by other objects:</br>"+strings.Join(referenced, "</br>"))
		}
		if len(predefined) > 0 {
			parts = append(parts, "Object(s) could not be deleted as they are predefined objects:</br>"+strings.Join(predefined, "</br>"))
		}
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprintf(w, `{"status": "failed", "message": %q}`, strings.Join(parts, "</br>"))
		return
	}
	for _, name := range names {
		delete(m.objects, name)
	}
	if m.afterDeleted != nil {
		m.afterDeleted(names)
	}
	w.Write([]byte(`{}`))
}

func (m *refMock) sentRequests() [][]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([][]string(nil), m.requests...)
}

func (m *refMock) exists(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.objects[name]
}

var roundsSettingsOnce sync.Once

func setupRounds(t *testing.T, mock *refMock) *Manager {
	t.Helper()
	server := httptest.NewServer(mock)
	t.Cleanup(func() {
		mock.mu.Lock()
		for n, g := range mock.gates {
			select {
			case <-g:
			default:
				close(g)
			}
			delete(mock.gates, n)
		}
		mock.mu.Unlock()
		server.Close()
	})
	config := openapi.NewConfiguration()
	config.Servers = openapi.ServerConfigurations{{URL: server.URL}}
	roundsSettingsOnce.Do(func() { ResponseProcessorDelay = 0 })
	oldDeadline, oldRounds, oldWindow := DeleteDeadline, maxDeleteRounds, BatchCollectionWindow
	BatchCollectionWindow = 10 * time.Millisecond
	t.Cleanup(func() {
		DeleteDeadline, maxDeleteRounds, BatchCollectionWindow = oldDeadline, oldRounds, oldWindow
	})
	return NewManager(openapi.NewAPIClient(config), nil, nil, "campus")
}

func queueDeletes(m *Manager, names ...string) map[string]string {
	ids := map[string]string{}
	for _, name := range names {
		ids[name] = m.AddDelete(context.Background(), "switchpoint", name)
	}
	return ids
}

func settledResult(t *testing.T, m *Manager, id string) (error, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := m.WaitForOperation(ctx, id, time.Minute)
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("operation %s never settled", id)
	}
	return err, true
}

func requireDeleted(t *testing.T, m *Manager, mock *refMock, ids map[string]string, names ...string) {
	t.Helper()
	for _, name := range names {
		if err, _ := settledResult(t, m, ids[name]); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if mock.exists(name) {
			t.Fatalf("%s still exists", name)
		}
	}
}

func requireFailed(t *testing.T, m *Manager, ids map[string]string, name, want string) {
	t.Helper()
	err, _ := settledResult(t, m, ids[name])
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("%s: err = %v, want %q", name, err, want)
	}
}

func names(prefix string, count int) []string {
	out := make([]string, count)
	for i := range out {
		out[i] = fmt.Sprintf("%s%03d", prefix, i)
	}
	return out
}

func TestDeleteRoundsResolveAChainOfDepthThree(t *testing.T) {
	mock := newRefMock("a", "b", "c")
	mock.referencedBy("a", endpointRef("b"))
	mock.referencedBy("b", endpointRef("c"))
	m := setupRounds(t, mock)
	ids := queueDeletes(m, "a", "b", "c")

	if diags := m.ExecuteBulk(context.Background(), "switchpoint", "DELETE"); diags.HasError() {
		t.Fatalf("unexpected error: %v", diags)
	}
	requireDeleted(t, m, mock, ids, "a", "b", "c")
}

func TestDeleteRoundsResolveReferencesAcrossChunks(t *testing.T) {
	all := names("n", 250)
	mock := newRefMock(all...)
	mock.referencedBy("n000", endpointRef("n249"))
	mock.referencedBy("n120", endpointRef("n240"))
	m := setupRounds(t, mock)
	ids := queueDeletes(m, all...)

	if diags := m.ExecuteBulk(context.Background(), "switchpoint", "DELETE"); diags.HasError() {
		t.Fatalf("unexpected error: %v", diags)
	}
	requireDeleted(t, m, mock, ids, all...)
	for _, request := range mock.sentRequests() {
		if len(request) > MaxDeleteBatchSize {
			t.Fatalf("a request had %d names, more than %d", len(request), MaxDeleteBatchSize)
		}
	}
}

func TestDeleteRoundsFailANameWithMixedBlockers(t *testing.T) {
	mock := newRefMock("x", "y", "z")
	mock.referencedBy("x", endpointRef("y"), DeleteBlocker{Type: "pair", Name: "AGG_AGG2"})
	m := setupRounds(t, mock)
	ids := queueDeletes(m, "x", "y", "z")

	m.ExecuteBulk(context.Background(), "switchpoint", "DELETE")
	requireFailed(t, m, ids, "x", "pair|AGG_AGG2|")
	requireDeleted(t, m, mock, ids, "y", "z")
	for _, request := range mock.sentRequests()[1:] {
		for _, name := range request {
			if name == "x" {
				t.Fatalf("x was resent after failing: %v", mock.sentRequests())
			}
		}
	}
}

func TestDeleteRoundsParseARejectedResend(t *testing.T) {
	all := names("e", 100)
	mock := newRefMock(all...)
	mock.referencedBy("e000", endpointRef("e001"))
	mock.static["e050"] = true
	m := setupRounds(t, mock)
	ids := queueDeletes(m, all...)

	m.ExecuteBulk(context.Background(), "switchpoint", "DELETE")
	requireFailed(t, m, ids, "e050", "static_connections")
	var deleted []string
	for _, name := range all {
		if name != "e050" {
			deleted = append(deleted, name)
		}
	}
	requireDeleted(t, m, mock, ids, deleted...)
}

func TestDeleteRoundsForgetAPredefinedNameInAResend(t *testing.T) {
	mock := newRefMock("a", "b", "Host")
	mock.referencedBy("a", endpointRef("b"))
	mock.predefined["Host"] = true
	m := setupRounds(t, mock)
	ids := queueDeletes(m, "a", "b", "Host")

	m.ExecuteBulk(context.Background(), "switchpoint", "DELETE")
	if err, _ := settledResult(t, m, ids["Host"]); err != nil || !strings.Contains(m.OperationWarning(ids["Host"]), "predefined") {
		t.Fatalf("Host: err = %v, warning = %q", err, m.OperationWarning(ids["Host"]))
	}
	requireDeleted(t, m, mock, ids, "a", "b")
}

func TestDeleteRoundsFailNamesBlockedByAFailedBlocker(t *testing.T) {
	mock := newRefMock("a", "b")
	mock.referencedBy("a", endpointRef("b"))
	mock.referencedBy("b", DeleteBlocker{Type: "pair", Name: "kept"})
	m := setupRounds(t, mock)
	ids := queueDeletes(m, "a", "b")
	maxDeleteRounds = 5

	m.ExecuteBulk(context.Background(), "switchpoint", "DELETE")
	requireFailed(t, m, ids, "b", "pair|kept|")
	requireFailed(t, m, ids, "a", "endpoint|b|")
	if got := len(mock.sentRequests()); got != 1 {
		t.Fatalf("got %d requests, want 1: a must fail in the re-check, not after the round cap", got)
	}
}

func TestDeleteRoundsFailANameBlockedByAForgottenPredefinedObject(t *testing.T) {
	mock := newRefMock("a", "Host")
	mock.referencedBy("a", endpointRef("Host"))
	mock.predefined["Host"] = true
	m := setupRounds(t, mock)
	ids := queueDeletes(m, "a", "Host")

	m.ExecuteBulk(context.Background(), "switchpoint", "DELETE")
	requireFailed(t, m, ids, "a", "endpoint|Host|")
}

func TestDeleteRoundsStopWithoutProgress(t *testing.T) {
	mock := newRefMock("a", "b")
	mock.referencedBy("a", endpointRef("b"))
	mock.referencedBy("b", endpointRef("a"))
	m := setupRounds(t, mock)
	ids := queueDeletes(m, "a", "b")

	m.ExecuteBulk(context.Background(), "switchpoint", "DELETE")
	requireFailed(t, m, ids, "a", "endpoint|b|")
	requireFailed(t, m, ids, "b", "endpoint|a|")
	if got := len(mock.sentRequests()); got != 1 {
		t.Fatalf("got %d requests, want 1: a round without progress ends the DELETE", got)
	}
}

func TestDeleteRoundsStopAtTheRoundCap(t *testing.T) {
	mock := newRefMock("n1", "n2", "n3", "n4", "n5")
	mock.referencedBy("n1", endpointRef("n2"))
	mock.referencedBy("n2", endpointRef("n3"))
	mock.referencedBy("n3", endpointRef("n4"))
	mock.referencedBy("n4", endpointRef("n5"))
	m := setupRounds(t, mock)
	ids := queueDeletes(m, "n1", "n2", "n3", "n4", "n5")
	maxDeleteRounds = 3

	m.ExecuteBulk(context.Background(), "switchpoint", "DELETE")
	requireDeleted(t, m, mock, ids, "n3", "n4", "n5")
	requireFailed(t, m, ids, "n1", "round limit (3) reached")
	requireFailed(t, m, ids, "n2", "round limit (3) reached")
}

func TestDeleteRoundsFailEverythingOnAnUnparseableReply(t *testing.T) {
	mock := newRefMock("a", "b", "c")
	mock.referencedBy("a", endpointRef("b"))
	mock.failRequest[3] = `{"message": "something unexpected"}`
	m := setupRounds(t, mock)
	ids := queueDeletes(m, "a", "b", "c")

	m.ExecuteBulk(context.Background(), "switchpoint", "DELETE")
	requireFailed(t, m, ids, "a", "something unexpected")
}

func TestDeleteRoundsStopAtTheDeadlineDuringBackoff(t *testing.T) {
	mock := newRefMock("a")
	mock.retriable[1] = 1
	m := setupRounds(t, mock)
	ids := queueDeletes(m, "a")
	DeleteDeadline = 200 * time.Millisecond

	start := time.Now()
	m.ExecuteBulk(context.Background(), "switchpoint", "DELETE")
	requireFailed(t, m, ids, "a", "delete deadline")
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("took %v, want the deadline to end the backoff wait", elapsed)
	}
}

func TestDeleteRoundsKeepDeletesWhenTheFollowUpReadHangs(t *testing.T) {
	mock := newRefMock("a", "keep")
	mock.getGate = make(chan struct{})
	m := setupRounds(t, mock)
	var releaseOnce sync.Once
	releaseGet := func() { releaseOnce.Do(func() { close(mock.getGate) }) }
	t.Cleanup(releaseGet)
	ids := queueDeletes(m, "a")
	DeleteDeadline = 300 * time.Millisecond

	done := make(chan struct{})
	go func() { m.ExecuteBulk(context.Background(), "switchpoint", "DELETE"); close(done) }()
	requireDeleted(t, m, mock, ids, "a")
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the DELETE didn't return at the deadline while the follow-up read hung")
	}
	releaseGet()
	time.Sleep(300 * time.Millisecond)
	res := m.resources["switchpoint"]
	res.ResponsesMutex.Lock()
	_, cached := res.Responses["keep"]
	res.ResponsesMutex.Unlock()
	if cached {
		t.Fatal("the follow-up read wrote the cache after the DELETE returned at its deadline")
	}
}

func TestDeleteRoundsCancelThroughTheBackgroundExecutor(t *testing.T) {
	for name, tc := range map[string]struct {
		all    []string
		gateAt int
		cancel func([]string) []string
	}{
		"single request":         {all: names("c", 3), gateAt: 1, cancel: func(all []string) []string { return all }},
		"second chunk in flight": {all: names("c", 150), gateAt: 2, cancel: func(all []string) []string { return all[100:] }},
	} {
		t.Run(name, func(t *testing.T) {
			mock := newRefMock(tc.all...)
			m := setupRounds(t, mock)
			entered, _ := mock.gate(tc.gateAt)
			waiterCtx := map[string]context.CancelFunc{}
			results := map[string]chan error{}
			for _, n := range tc.all {
				id := m.AddDelete(context.Background(), "switchpoint", n)
				ctx, cancel := context.WithCancel(context.Background())
				waiterCtx[n] = cancel
				results[n] = make(chan error, 1)
				go func(id string, ch chan error) { ch <- m.WaitForOperation(ctx, id, time.Minute) }(id, results[n])
			}
			executed := make(chan struct{})
			go func() { m.ExecuteAllPendingOperations(context.Background()); close(executed) }()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("the gated request was never sent")
			}
			for _, n := range tc.cancel(tc.all) {
				waiterCtx[n]()
			}
			select {
			case <-executed:
			case <-time.After(5 * time.Second):
				t.Fatal("the batch didn't abort after every unfinished waiter was cancelled")
			}
			for _, n := range tc.cancel(tc.all) {
				if err := <-results[n]; !errors.Is(err, context.Canceled) {
					t.Fatalf("%s: waiter returned %v", n, err)
				}
			}
			if got := len(mock.sentRequests()); got != tc.gateAt {
				t.Fatalf("got %d requests, want no request after the cancelled one", got)
			}
			for _, cancel := range waiterCtx {
				cancel()
			}
		})
	}
}

func TestDeleteRoundsDropACancelledQueuedName(t *testing.T) {
	all := names("q", 150)
	mock := newRefMock(all...)
	m := setupRounds(t, mock)
	entered, release := mock.gate(1)
	ids := queueDeletes(m, all...)
	cancelled := "q120"
	ctx, cancel := context.WithCancel(context.Background())
	waited := make(chan error, 1)
	go func() { waited <- m.WaitForOperation(ctx, ids[cancelled], time.Minute) }()

	done := make(chan struct{})
	go func() { m.ExecuteBulk(context.Background(), "switchpoint", "DELETE"); close(done) }()
	<-entered
	cancel()
	<-waited
	time.Sleep(20 * time.Millisecond)
	close(release)
	<-done

	for _, request := range mock.sentRequests()[1:] {
		for _, n := range request {
			if n == cancelled {
				t.Fatalf("the cancelled name was sent: %v", request)
			}
		}
	}
	if !mock.exists(cancelled) {
		t.Fatal("the cancelled name must not be deleted")
	}
	requireFailed(t, m, ids, cancelled, "cancelled")
}

func TestDeleteRoundsDropACancelledNameBeforeARetry(t *testing.T) {
	mock := newRefMock("a", "b")
	mock.retriable[1] = 1
	m := setupRounds(t, mock)
	ids := queueDeletes(m, "a", "b")
	ctx, cancel := context.WithCancel(context.Background())
	waited := make(chan error, 1)
	go func() { waited <- m.WaitForOperation(ctx, ids["b"], time.Minute) }()
	mock.afterDeleted = nil

	done := make(chan struct{})
	go func() { m.ExecuteBulk(context.Background(), "switchpoint", "DELETE"); close(done) }()
	for len(mock.sentRequests()) < 1 {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-waited
	<-done

	requests := mock.sentRequests()
	if len(requests) < 2 || strings.Join(requests[1], ",") != "a" {
		t.Fatalf("requests = %v, want the retry without the cancelled name", requests)
	}
	requireDeleted(t, m, mock, ids, "a")
	requireFailed(t, m, ids, "b", "cancelled")
}

func TestDeleteRoundsUseTheOutcomeOfACancelledInFlightName(t *testing.T) {
	for name, tc := range map[string]struct {
		keptByPair bool
		wantY      string
	}{
		"Verity deletes it": {},
		"Verity rejects it": {keptByPair: true, wantY: "endpoint|x|"},
	} {
		t.Run(name, func(t *testing.T) {
			mock := newRefMock("x", "y")
			mock.referencedBy("y", endpointRef("x"))
			if tc.keptByPair {
				mock.referencedBy("x", DeleteBlocker{Type: "pair", Name: "kept"})
			}
			m := setupRounds(t, mock)
			entered, release := mock.gate(2)
			if tc.keptByPair {
				entered, release = mock.gate(1)
			}
			ids := queueDeletes(m, "x", "y")
			ctx, cancel := context.WithCancel(context.Background())
			waited := make(chan error, 1)
			go func() { waited <- m.WaitForOperation(ctx, ids["x"], time.Minute) }()

			done := make(chan struct{})
			go func() { m.ExecuteBulk(context.Background(), "switchpoint", "DELETE"); close(done) }()
			<-entered
			cancel()
			<-waited
			time.Sleep(20 * time.Millisecond)
			close(release)
			<-done

			if tc.wantY == "" {
				if mock.exists("x") {
					t.Fatal("Verity deleted x, so it must count as deleted")
				}
				requireDeleted(t, m, mock, ids, "y")
				return
			}
			requireFailed(t, m, ids, "y", tc.wantY)
			for _, request := range mock.sentRequests()[1:] {
				for _, n := range request {
					if n == "x" {
						t.Fatalf("x was resent after Verity rejected it: %v", mock.sentRequests())
					}
				}
			}
		})
	}
}

func TestDeleteRoundsDontTimeOutWaiters(t *testing.T) {
	mock := newRefMock("a", "b")
	mock.referencedBy("a", endpointRef("b"))
	m := setupRounds(t, mock)
	entered, release := mock.gate(1)
	ids := queueDeletes(m, "a", "b")
	waitedB := make(chan error, 1)
	waitedA := make(chan error, 1)
	go func() { waitedB <- m.WaitForOperation(context.Background(), ids["b"], 50*time.Millisecond) }()
	go func() { waitedA <- m.WaitForOperation(context.Background(), ids["a"], 50*time.Millisecond) }()

	done := make(chan struct{})
	go func() { m.ExecuteBulk(context.Background(), "switchpoint", "DELETE"); close(done) }()
	<-entered
	time.Sleep(300 * time.Millisecond)
	close(release)
	defer func() { <-done }()
	if err := <-waitedB; err != nil {
		t.Fatalf("b's waiter (active request) returned %v", err)
	}
	if err := <-waitedA; err != nil {
		t.Fatalf("a's waiter (deferred) returned %v", err)
	}
}

func TestDeleteRoundsLeaveALaterOperationForTheSameNameAlone(t *testing.T) {
	mock := newRefMock("a")
	m := setupRounds(t, mock)
	entered, release := mock.gate(1)
	ids := queueDeletes(m, "a")

	done := make(chan struct{})
	go func() { m.ExecuteBulk(context.Background(), "switchpoint", "DELETE"); close(done) }()
	<-entered
	later := m.AddDelete(context.Background(), "switchpoint", "a")
	close(release)
	<-done

	requireDeleted(t, m, mock, ids, "a")
	m.operationMutex.Lock()
	op := m.pendingOperations[later]
	status := op.Status
	m.operationMutex.Unlock()
	if status != OperationPending {
		t.Fatalf("the later operation's status is %v, want it untouched by the earlier batch", status)
	}
}

func TestDeleteRoundsDontConfuseABlockerOfAnotherTypeWithTheSameName(t *testing.T) {
	mock := newRefMock("x", "y")
	mock.referencedBy("x", DeleteBlocker{Type: "pair", Name: "y"})
	m := setupRounds(t, mock)
	ids := queueDeletes(m, "x", "y")
	maxDeleteRounds = 5

	m.ExecuteBulk(context.Background(), "switchpoint", "DELETE")
	requireFailed(t, m, ids, "x", "pair|y|")
	requireDeleted(t, m, mock, ids, "y")
	if got := len(mock.sentRequests()); got > 2 {
		t.Fatalf("got %d requests: x must fail at once, a pair isn't the endpoint y being deleted", got)
	}
}

func TestDeleteRoundsClaimOperationsTogetherWithTheQueue(t *testing.T) {
	m := setupRounds(t, newRefMock("a"))
	first := queueDeletes(m, "a")["a"]
	operations, extracted := m.createExtractor("switchpoint", "DELETE")()
	later := m.AddDelete(context.Background(), "switchpoint", "a")

	if len(extracted) != 1 || extracted[0] != "a" {
		t.Fatalf("extracted %v, want [a]", extracted)
	}
	claim, _ := operations["a"].(deleteClaim)
	if len(claim) != 1 || claim[0] != first {
		t.Fatalf("claimed %v, want only the operation queued before the extraction (%s)", claim, first)
	}
	m.operationMutex.Lock()
	firstStatus, laterStatus := m.pendingOperations[first].Status, m.pendingOperations[later].Status
	m.operationMutex.Unlock()
	if firstStatus != OperationExecuting || laterStatus != OperationPending {
		t.Fatalf("statuses: first %v, later %v; want executing and pending", firstStatus, laterStatus)
	}
}

func TestDeleteRoundsResolveAnUnresolvedReferenceReply(t *testing.T) {
	mock := newRefMock("a", "b", "c")
	mock.unresolvedBy["a"] = "b"
	mock.static["c"] = true
	m := setupRounds(t, mock)
	ids := queueDeletes(m, "a", "b", "c")
	m.ExecuteBulk(context.Background(), "switchpoint", "DELETE")

	requireDeleted(t, m, mock, ids, "a", "b")
	requireFailed(t, m, ids, "c", "static_connections")
}
