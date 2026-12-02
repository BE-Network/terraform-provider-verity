package bulkops

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"terraform-provider-verity/internal/utils"
)

var maxDeleteRounds = 10

type deleteOutcome int

const (
	deletePending deleteOutcome = iota
	deleteDeleted
	deleteFailed
	deleteForgotten
	deleteCancelled
)

type deleteRun struct {
	m        *Manager
	config   BulkOperationConfig
	ctx      context.Context
	batchCtx context.Context

	mu        sync.Mutex
	order     []string
	ids       map[string][]string
	outcome   map[string]deleteOutcome
	lastBlock map[string]DeleteBlock

	diagnostics diag.Diagnostics
	failed      []string
	stopped     bool
}

func (m *Manager) deleteWithRounds(ctx context.Context, config BulkOperationConfig, names []string, operations map[string]interface{}) diag.Diagnostics {
	batchCtx, cancel := context.WithTimeout(context.Background(), DeleteDeadline)
	defer cancel()

	run := &deleteRun{
		m:         m,
		config:    config,
		ctx:       ctx,
		batchCtx:  batchCtx,
		ids:       make(map[string][]string),
		outcome:   make(map[string]deleteOutcome),
		lastBlock: make(map[string]DeleteBlock),
	}
	run.capture(names, operations)
	if len(run.order) == 0 {
		return nil
	}
	defer run.settleRemaining(errors.New("the DELETE did not complete"))

	watcherDone := make(chan struct{})
	defer close(watcherDone)
	go run.watchAbandoned(cancel, watcherDone)

	for round := 1; ; round++ {
		pending := run.pendingNames()
		if len(pending) == 0 {
			break
		}
		progressed := false
		for start := 0; start < len(pending) && !run.stopped; start += MaxDeleteBatchSize {
			end := start + MaxDeleteBatchSize
			if end > len(pending) {
				end = len(pending)
			}
			if run.deleteChunk(pending[start:end]) {
				progressed = true
			}
		}
		if run.stopped {
			break
		}
		if run.recheckDeferred() {
			progressed = true
		}
		remaining := run.pendingNames()
		if len(remaining) == 0 {
			break
		}
		if !progressed {
			run.failDeferred(remaining, "")
			break
		}
		if round >= maxDeleteRounds {
			run.failDeferred(remaining, fmt.Sprintf("round limit (%d) reached", maxDeleteRounds))
			break
		}
	}

	if len(run.failed) > 0 {
		sort.Strings(run.failed)
		run.diagnostics.AddError(fmt.Sprintf("Some %s objects could not be deleted", config.ResourceType),
			fmt.Sprintf("The API rejected deleting: %s", strings.Join(run.failed, ", ")))
	} else if !run.diagnostics.HasError() {
		config.UpdateRecentOps()
	}
	return run.diagnostics
}

type deleteClaim []string

func (m *Manager) claimDeleteOperationsLocked(resourceType string, storeKeys []string) map[string]deleteClaim {
	wanted := make(map[string]bool, len(storeKeys))
	for _, key := range storeKeys {
		wanted[key] = true
	}
	claims := make(map[string]deleteClaim, len(storeKeys))
	m.operationMutex.Lock()
	defer m.operationMutex.Unlock()
	for opID, op := range m.pendingOperations {
		if op.ResourceType != resourceType || op.OperationType != "DELETE" || op.Status != OperationPending || !wanted[op.StoreKey] {
			continue
		}
		op.Status = OperationExecuting
		op.ExecutionStartTime = time.Time{}
		claims[op.StoreKey] = append(claims[op.StoreKey], opID)
	}
	return claims
}

func (r *deleteRun) capture(names []string, operations map[string]interface{}) {
	for _, name := range names {
		if _, seen := r.outcome[name]; seen {
			continue
		}
		r.order = append(r.order, name)
		r.outcome[name] = deletePending
		claim, _ := operations[name].(deleteClaim)
		r.ids[name] = append(r.ids[name], claim...)
	}
}

func (r *deleteRun) pendingNames() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var names []string
	for _, name := range r.order {
		if r.outcome[name] == deletePending {
			names = append(names, name)
		}
	}
	return names
}

func (r *deleteRun) setOutcome(name string, outcome deleteOutcome) {
	r.mu.Lock()
	r.outcome[name] = outcome
	r.mu.Unlock()
}

func (r *deleteRun) settle(names []string, outcome deleteOutcome, opErr error, warning string) {
	var ids []string
	for _, name := range names {
		r.setOutcome(name, outcome)
		ids = append(ids, r.ids[name]...)
		if outcome == deleteFailed || outcome == deleteCancelled {
			r.failed = append(r.failed, name)
		}
	}
	r.m.settleOperationIDs(ids, opErr, warning)
}

func (r *deleteRun) abandoned(name string) bool {
	ids := r.ids[name]
	if len(ids) == 0 {
		return false
	}
	r.m.operationMutex.Lock()
	defer r.m.operationMutex.Unlock()
	for _, id := range ids {
		if op := r.m.pendingOperations[id]; op != nil && !op.Abandoned {
			return false
		}
	}
	return true
}

func (r *deleteRun) dropAbandoned(names []string) ([]string, bool) {
	var keep, dropped []string
	for _, name := range names {
		if r.abandoned(name) {
			dropped = append(dropped, name)
		} else {
			keep = append(keep, name)
		}
	}
	if len(dropped) > 0 {
		r.settle(dropped, deleteCancelled, errors.New("cancelled before it was sent"), "")
	}
	return keep, len(dropped) > 0
}

func (r *deleteRun) watchAbandoned(cancel context.CancelFunc, done <-chan struct{}) {
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-r.batchCtx.Done():
			return
		case <-ticker.C:
			unfinished := r.pendingNames()
			if len(unfinished) == 0 {
				continue
			}
			allAbandoned := true
			for _, name := range unfinished {
				if !r.abandoned(name) {
					allAbandoned = false
					break
				}
			}
			if allAbandoned {
				cancel()
				return
			}
		}
	}
}

func (r *deleteRun) batchError() error {
	if errors.Is(r.batchCtx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("delete deadline (%s) reached", DeleteDeadline)
	}
	return errors.New("cancelled")
}

func withAPIReason(err error) error {
	reason := utils.APIErrorMessage(err)
	if reason == "" || strings.Contains(err.Error(), reason) {
		return err
	}
	return fmt.Errorf("%w: %s", err, reason)
}

func (r *deleteRun) stop(sent []string, err error) {
	err = withAPIReason(err)
	r.stopped = true
	r.settle(sent, deleteFailed, err, "")
	rest := r.pendingNames()
	if len(rest) > 0 {
		r.settle(rest, deleteFailed, fmt.Errorf("not sent because %s", err), "")
	}
	r.diagnostics.AddError(fmt.Sprintf("Failed to execute bulk %s DELETE operation", r.config.ResourceType), bulkErrorDetail(err))
}

func (r *deleteRun) deleteChunk(chunk []string) bool {
	progressed := false
	toSend := chunk
	for len(toSend) > 0 {
		resp, sent, err := r.send(toSend)
		if len(sent) < len(toSend) {
			progressed = true
		}
		if len(sent) == 0 {
			return progressed
		}
		if err == nil {
			r.settle(sent, deleteDeleted, nil, "")
			r.processResponse(resp, sent)
			return true
		}
		if r.batchCtx.Err() != nil {
			r.stop(sent, r.batchError())
			return true
		}
		blocks, ok := ParseDeleteReply(utils.APIErrorMessage(err), sent)
		if !ok {
			r.stop(sent, err)
			return true
		}
		tflog.Warn(r.ctx, fmt.Sprintf("Bulk %s DELETE was rejected for specific objects", r.config.ResourceType), map[string]interface{}{
			"rejection": utils.APIErrorMessage(err),
		})
		var next []string
		for _, name := range sent {
			block, blocked := blocks[name]
			if !blocked {
				next = append(next, name)
				continue
			}
			progressed = r.handleBlocked(name, block) || progressed
		}
		if len(next) == len(sent) {
			return progressed
		}
		toSend = next
	}
	return progressed
}

func (r *deleteRun) handleBlocked(name string, block DeleteBlock) bool {
	r.mu.Lock()
	r.lastBlock[name] = block
	r.mu.Unlock()
	switch {
	case block.Category == DeleteBlockedPredefined:
		r.settle([]string{name}, deleteForgotten, nil,
			fmt.Sprintf("%s %q is a predefined object and can't be deleted. It was removed from Terraform state only.", r.config.ResourceType, name))
		return true
	case r.resolvable(block) && !r.abandoned(name):
		return false
	default:
		r.settle([]string{name}, deleteFailed, fmt.Errorf("%s %q could not be deleted: %s", r.config.ResourceType, name, block.Reason), "")
		return true
	}
}

func (r *deleteRun) resolvable(block DeleteBlock) bool {
	if (block.Category != DeleteBlockedReferenced && block.Category != DeleteBlockedUnresolved) || len(block.Blockers) == 0 || block.ObjectType == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, blocker := range block.Blockers {
		if blocker.Type != block.ObjectType {
			return false
		}
		outcome, inRun := r.outcome[blocker.Name]
		if !inRun || (outcome != deletePending && outcome != deleteDeleted) {
			return false
		}
	}
	return true
}

func (r *deleteRun) recheckDeferred() bool {
	changed := false
	for _, name := range r.pendingNames() {
		r.mu.Lock()
		block, deferred := r.lastBlock[name]
		r.mu.Unlock()
		if !deferred {
			continue
		}
		if r.abandoned(name) {
			r.settle([]string{name}, deleteCancelled, errors.New("cancelled"), "")
			changed = true
			continue
		}
		if !r.resolvable(block) {
			r.settle([]string{name}, deleteFailed, fmt.Errorf("%s %q could not be deleted: %s", r.config.ResourceType, name, block.Reason), "")
			changed = true
		}
	}
	return changed
}

func (r *deleteRun) failDeferred(names []string, limit string) {
	for _, name := range names {
		r.mu.Lock()
		block, known := r.lastBlock[name]
		r.mu.Unlock()
		reason := "it is still referenced by other objects being deleted"
		if known {
			reason = block.Reason
		}
		if limit != "" {
			reason = limit + "; " + reason
		}
		r.settle([]string{name}, deleteFailed, fmt.Errorf("%s %q could not be deleted: %s", r.config.ResourceType, name, reason), "")
	}
}

func (r *deleteRun) send(names []string) (*http.Response, []string, error) {
	retry := utils.DefaultRetryConfig()
	current := names
	var lastErr error
	for attempt := 0; attempt < retry.MaxRetries; attempt++ {
		if attempt > 0 {
			timer := time.NewTimer(utils.CalculateBackoff(attempt, retry))
			select {
			case <-r.batchCtx.Done():
				timer.Stop()
				return nil, current, r.batchError()
			case <-timer.C:
			}
		}
		current, _ = r.dropAbandoned(current)
		if len(current) == 0 {
			return nil, nil, nil
		}
		if r.batchCtx.Err() != nil {
			return nil, current, r.batchError()
		}
		operations := make(map[string]interface{}, len(current))
		for _, name := range current {
			operations[name] = true
		}
		request, err := r.config.prepareRequest(operations)
		if err != nil {
			return nil, current, err
		}
		attemptCtx, cancel := context.WithTimeout(r.batchCtx, OperationTimeout)
		resp, err := r.config.ExecuteRequest(attemptCtx, request)
		cancel()
		if err == nil {
			return resp, current, nil
		}
		lastErr = err
		if r.batchCtx.Err() != nil || !utils.IsRetriableError(err) {
			return nil, current, err
		}
	}
	return nil, current, lastErr
}

func (r *deleteRun) processResponse(resp *http.Response, sent []string) {
	if resp == nil || r.config.ProcessResponse == nil {
		return
	}
	operations := make(map[string]interface{}, len(sent))
	for _, name := range sent {
		operations[name] = true
	}
	followUpCtx, cancel := context.WithCancel(context.WithoutCancel(r.ctx))
	defer cancel()
	stopAtDeadline := context.AfterFunc(r.batchCtx, cancel)
	defer stopAtDeadline()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := r.config.ProcessResponse(followUpCtx, resp, operations); err != nil {
			tflog.Warn(r.ctx, fmt.Sprintf("Post-processing failed for bulk %s DELETE operation: %v", r.config.ResourceType, err))
		}
	}()
	select {
	case <-done:
	case <-r.batchCtx.Done():
		<-done
		tflog.Warn(r.ctx, fmt.Sprintf("Post-processing for bulk %s DELETE stopped at the delete deadline; the deletes stand", r.config.ResourceType))
	}
}

func (r *deleteRun) settleRemaining(err error) {
	rest := r.pendingNames()
	if len(rest) > 0 {
		r.settle(rest, deleteFailed, err, "")
	}
}

func (m *Manager) settleOperationIDs(ids []string, opErr error, warning string) {
	var idsToClose []string
	m.operationMutex.Lock()
	for _, opID := range ids {
		op := m.pendingOperations[opID]
		if op == nil || (op.Status != OperationPending && op.Status != OperationExecuting) {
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
