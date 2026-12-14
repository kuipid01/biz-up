package deliveries

import (
	"errors"
	"testing"

	"gorm.io/gorm"
)

func TestValidTransition(t *testing.T) {
	cases := []struct {
		from, to string
		want     bool
	}{
		{StatusAssigned, StatusAccepted, true},
		{StatusAssigned, StatusArrived, true},
		{StatusAccepted, StatusArrived, true},
		{StatusArrived, StatusPickedUp, true},
		{StatusPickedUp, StatusInTransit, true},
		{StatusPickedUp, StatusDelivered, true},
		{StatusInTransit, StatusDelivered, true},
		{StatusInTransit, StatusFailed, true},
		{StatusFailed, StatusAssigned, true},
		{StatusUnassigned, StatusAssigned, false},
		{StatusUnassigned, StatusDelivered, false},
		{StatusAssigned, StatusDelivered, false},
		{StatusDelivered, StatusFailed, false},
		{StatusCancelled, StatusAssigned, false},
		{StatusReturned, StatusDelivered, false},
	}
	for _, tc := range cases {
		t.Run(tc.from+"_to_"+tc.to, func(t *testing.T) {
			if got := validTransition(tc.from, tc.to); got != tc.want {
				t.Fatalf("validTransition(%q,%q)=%v, want %v", tc.from, tc.to, got, tc.want)
			}
		})
	}
}

func TestValidateTransitionRequiresReason(t *testing.T) {
	for _, status := range []string{StatusFailed, StatusReturned} {
		if err := validateTransition(StatusInTransit, TransitionInput{Status: status}); !errors.Is(err, errIssueReasonRequired) {
			t.Fatalf("%s without a reason: got %v, want errIssueReasonRequired", status, err)
		}
		if err := validateTransition(StatusInTransit, TransitionInput{Status: status, Reason: "customer_unavailable"}); err != nil {
			t.Fatalf("%s with a reason: %v", status, err)
		}
	}
	if err := validateTransition(StatusAssigned, TransitionInput{Status: StatusDelivered}); !errors.Is(err, errInvalidTransition) {
		t.Fatalf("delivery straight from assigned: got %v, want errInvalidTransition", err)
	}
	if err := validateTransition(StatusInTransit, TransitionInput{Status: StatusDelivered}); err != nil {
		t.Fatalf("delivered without a reason: %v", err)
	}
	if err := validateTransition(StatusDelivered, TransitionInput{Status: StatusDelivered}); !errors.Is(err, errInvalidTransition) {
		t.Fatalf("delivered twice: got %v, want errInvalidTransition", err)
	}
}

func TestRiderCanTransition(t *testing.T) {
	if !RiderCanTransition(StatusAssigned, StatusAccepted) {
		t.Fatal("rider should be able to accept an assigned delivery")
	}
	if !RiderCanTransition(StatusInTransit, StatusDelivered) {
		t.Fatal("rider should be able to complete an in-transit delivery")
	}
	if RiderCanTransition(StatusInTransit, StatusCancelled) {
		t.Fatal("riders must not cancel deliveries")
	}
	if RiderCanTransition(StatusAssigned, StatusDelivered) {
		t.Fatal("rider cannot skip the pickup lifecycle")
	}
}

func TestValidateTracking(t *testing.T) {
	lat, lng, accuracy, eta := 6.45, 3.39, 12.0, 25
	valid := RiderTrackingInput{Latitude: &lat, Longitude: &lng, AccuracyM: &accuracy}
	if err := validateTracking(valid); err != nil {
		t.Fatalf("valid location: %v", err)
	}
	if err := validateTracking(RiderTrackingInput{ETAMinutes: &eta}); err != nil {
		t.Fatalf("valid ETA: %v", err)
	}
	if err := validateTracking(RiderTrackingInput{}); !errors.Is(err, errTrackingEmpty) {
		t.Fatalf("empty tracking update: got %v", err)
	}
	badLat := 91.0
	if err := validateTracking(RiderTrackingInput{Latitude: &badLat, Longitude: &lng}); !errors.Is(err, errTrackingCoordinates) {
		t.Fatalf("invalid latitude: got %v", err)
	}
	badETA := 0
	if err := validateTracking(RiderTrackingInput{ETAMinutes: &badETA}); !errors.Is(err, errTrackingETA) {
		t.Fatalf("invalid ETA: got %v", err)
	}
}

func TestStatusFilterGroupsMatchThePageTabs(t *testing.T) {
	contains := func(statuses []string, want string) bool {
		for _, status := range statuses {
			if status == want {
				return true
			}
		}
		return false
	}
	awaiting, exact := statusFilter("awaiting_pickup")
	if exact || !contains(awaiting, StatusUnassigned) || !contains(awaiting, StatusArrived) || contains(awaiting, StatusPickedUp) {
		t.Fatalf("awaiting pickup group = %v exact=%v", awaiting, exact)
	}
	progress, exact := statusFilter("in_progress")
	if exact || !contains(progress, StatusPickedUp) || !contains(progress, StatusInTransit) || contains(progress, StatusAssigned) {
		t.Fatalf("in progress group = %v exact=%v", progress, exact)
	}
	active, _ := statusFilter("active")
	if !contains(active, StatusAssigned) || contains(active, StatusUnassigned) || contains(active, StatusDelivered) {
		t.Fatalf("active group = %v", active)
	}
	issues, _ := statusFilter("issues")
	if !contains(issues, StatusFailed) || !contains(issues, StatusReturned) || contains(issues, StatusCancelled) {
		t.Fatalf("issues group = %v", issues)
	}
	delivered, exact := statusFilter("delivered")
	if !exact || len(delivered) != 1 || delivered[0] != StatusDelivered {
		t.Fatalf("delivered filter = %v exact=%v", delivered, exact)
	}
}

func TestRiderAvailabilityIsNeverInferred(t *testing.T) {
	cases := []struct {
		name              string
		active, available bool
		activeDeliveries  int64
		want              string
	}{
		{"active with no work", true, true, 0, "available"},
		{"active with a delivery", true, true, 2, "delivering"},
		{"merchant switched off", true, false, 0, "offline"},
		{"inactive rider", false, true, 0, "offline"},
		{"inactive despite history", false, true, 3, "offline"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := riderAvailability(tc.active, tc.available, tc.activeDeliveries); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestKnownStatus(t *testing.T) {
	for _, status := range []string{StatusAccepted, StatusArrived, StatusPickedUp, StatusInTransit, StatusDelivered, StatusFailed, StatusReturned, StatusCancelled} {
		if !knownStatus(status) {
			t.Fatalf("knownStatus(%q) = false", status)
		}
	}
	for _, status := range []string{"", "assigned", "unassigned", "bogus"} {
		if knownStatus(status) {
			t.Fatalf("knownStatus(%q) = true, but it is not a valid transition target", status)
		}
	}
}

func TestHTTPCodeMapping(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"missing delivery", gorm.ErrRecordNotFound, 404},
		{"duplicate delivery", errDuplicateDelivery, 409},
		{"rider busy", errRiderUnavailable, 409},
		{"rider not verified", errRiderNotVerified, 422},
		{"rider without photo", errRiderPhotoRequired, 422},
		{"tracking empty", errTrackingEmpty, 400},
		{"tracking coordinates", errTrackingCoordinates, 400},
		{"tracking inactive", errTrackingInactive, 409},
		{"invalid transition", errInvalidTransition, 409},
		{"missing address", errMissingAddress, 422},
		{"missing reason", errIssueReasonRequired, 400},
		{"missing input", errors.New("rider and signed-in actor are required"), 400},
		{"unexpected", errors.New("database exploded"), 500},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := httpCode(tc.err); got != tc.want {
				t.Fatalf("httpCode(%v) = %d, want %d", tc.err, got, tc.want)
			}
		})
	}
}
