package main

import (
	"context"
	"net/http"
	"time"
)

// FileApprovalReview is an exact candidate captured before file mutation,
// never a second read of a path supplied by a browser or a model. It belongs
// only to one live approval and is never included in events or model messages.
type FileApprovalReview struct {
	Path    string `json:"path"`
	Before  string `json:"before"`
	After   string `json:"after"`
	Created bool   `json:"created"`
}

type pendingFileReview struct {
	candidate FileApprovalReview
	chatID    string
	runID     string
	ctx       context.Context
	deadline  time.Time
}

// Caller holds a.mu and already registered the exact pending decision ID.
// Existing read/write limits (2 MiB for each version) still apply.
func (a *App) registerPendingReviewLocked(ctx context.Context, id, op string, deadline time.Time, candidate *FileApprovalReview) bool {
	if candidate == nil || (op != "write" && op != "edit") || !a.busy || a.closing || a.runID == "" || a.state == nil || a.workingChatIDLocked() == "" || ctx.Err() != nil || len(candidate.Before) > 2<<20 || len(candidate.After) > 2<<20 {
		return false
	}
	if a.pendingReviews == nil {
		a.pendingReviews = make(map[string]pendingFileReview)
	}
	a.pendingReviews[id] = pendingFileReview{
		candidate: *candidate,
		chatID:    a.workingChatIDLocked(), runID: a.runID, ctx: ctx, deadline: deadline,
	}
	return true
}

func (a *App) approvalReviewAPI(w http.ResponseWriter, r *http.Request) {
	// The same authenticated local API/method guard as other requests
	// wraps this handler. Never accept path or file data from the caller.
	var req struct {
		ID string `json:"id"`
	}
	if !decode(w, r, &req) {
		return
	}
	a.mu.Lock()
	review, exists := a.pendingReviews[req.ID]
	active := exists && a.pending[req.ID] != nil && a.busy && !a.closing && a.state != nil &&
		a.runID == review.runID && a.workingChatIDLocked() == review.chatID && a.state.Active == review.chatID &&
		review.ctx.Err() == nil && time.Now().Before(review.deadline)
	a.mu.Unlock()
	if !active {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Approval review expired or unavailable"})
		return
	}
	// Strings are immutable. Encode outside the lock so even a large
	// exact review doesn't block normal cancellation or approval.
	writeJSON(w, http.StatusOK, review.candidate)
}
