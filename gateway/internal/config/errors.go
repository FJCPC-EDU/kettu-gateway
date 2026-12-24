package config

import (
	"fmt"
	"strings"

	"github.com/kettu-plugins/kettu-model-router/gateway/internal/types"
)

// ConflictError wraps types.ErrConflict with optional metadata such as Reason ("cycle", "too_deep",
// "port_busy") or ReferencedBy (the IDs of groups that still reference a deleted upstream or group),
// allowing the JSON-RPC control plane to populate error.data cleanly.
type ConflictError struct {
	Message      string
	Reason       string
	ReferencedBy []string
}

func (e *ConflictError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	if len(e.ReferencedBy) > 0 {
		return fmt.Sprintf("conflict: referenced by %s", strings.Join(e.ReferencedBy, ", "))
	}
	if e.Reason != "" {
		return "conflict: " + e.Reason
	}
	return types.ErrConflict.Error()
}

func (e *ConflictError) Unwrap() error {
	return types.ErrConflict
}

// GroupGraphError wraps types.ValidationError with a machine-readable Reason ("cycle" or "too_deep")
// as required by rpc-protocol.md §5.2.
type GroupGraphError struct {
	*types.ValidationError
	Reason string
}

func (e *GroupGraphError) Unwrap() error {
	return e.ValidationError
}
