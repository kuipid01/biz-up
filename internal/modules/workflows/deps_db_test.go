package workflows

import (
	"errors"
	"testing"

	apperrors "github.com/kuipid01/bizup/internal/platform/errors"
)

func TestAllCallerFixable(t *testing.T) {
	if !allCallerFixable([]error{
		apperrors.Invalid(errors.New("no courier for this route")),
		apperrors.Conflict(errors.New("address needs correction")),
	}) {
		t.Fatal("expected provider rejections to be caller-fixable")
	}
	if allCallerFixable([]error{
		apperrors.Invalid(errors.New("no courier for this route")),
		errors.New("provider request failed"),
	}) {
		t.Fatal("a transport failure must not be classified as caller-fixable")
	}
	if allCallerFixable(nil) {
		t.Fatal("no failures must not be classified as caller-fixable")
	}
}

func TestProviderFailureReasonDoesNotDuplicateProviderName(t *testing.T) {
	if got := providerFailureReason("shipbubble", errors.New("shipbubble: no courier")); got != "shipbubble: no courier" {
		t.Fatalf("reason = %q", got)
	}
	if got := providerFailureReason("shipbubble", errors.New("no courier")); got != "shipbubble: no courier" {
		t.Fatalf("reason = %q", got)
	}
}
