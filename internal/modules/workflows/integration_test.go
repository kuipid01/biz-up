package workflows

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kuipid01/bizup/internal/database"
)

// testDB connects to the project database. Tests are skipped (not failed) when
// PostgreSQL is not running, so `go test ./...` stays usable offline.
func testDB(t *testing.T) *gorm.DB {
	t.Helper()
	port, _ := strconv.Atoi(defaultEnv("DB_PORT", "5432"))
	dsn := (&url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(defaultEnv("DB_USER", "postgres"), os.Getenv("DB_PASSWORD")),
		Host:     fmt.Sprintf("%s:%d", defaultEnv("DB_HOST", "localhost"), port),
		Path:     "/" + defaultEnv("DB_NAME", "bizup"),
		RawQuery: "sslmode=disable",
	}).String()
	db, err := database.Connect(dsn)
	if err != nil {
		t.Skipf("postgres unavailable, skipping integration test: %v", err)
	}
	return db
}

func defaultEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func cleanup(t *testing.T, db *gorm.DB, businessID uuid.UUID) {
	t.Helper()
	db.Exec("DELETE FROM automation_node_executions WHERE business_id = ?", businessID)
	db.Exec("DELETE FROM automation_executions WHERE business_id = ?", businessID)
	db.Exec("DELETE FROM automation_events WHERE business_id = ?", businessID)
	db.Exec("DELETE FROM automation_workflow_versions WHERE business_id = ?", businessID)
	db.Exec("DELETE FROM automation_workflows WHERE business_id = ?", businessID)
	db.Exec("DELETE FROM automation_riders WHERE business_id = ?", businessID)
	db.Exec("DELETE FROM automation_providers WHERE business_id = ?", businessID)
	db.Exec("DELETE FROM businesses WHERE id = ?", businessID)
}

// seedActiveBusiness inserts the workspace row that the event dispatcher
// requires before it will process a business event.
func seedActiveBusiness(t *testing.T, db *gorm.DB, businessID uuid.UUID) {
	t.Helper()
	if err := db.Exec(`INSERT INTO businesses (id, name, business_type, country, currency, status)
		VALUES (?, 'Workflow test', 'retail', 'NG', 'NGN', 'active')`, businessID).Error; err != nil {
		t.Fatalf("create business: %v", err)
	}
}

func TestWorkflowEndToEnd(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	businessID := uuid.New()
	t.Cleanup(func() { cleanup(t, db, businessID) })
	seedActiveBusiness(t, db, businessID)

	deps := NewDBDeps(db, nil)
	// Production wiring injects the deliveries service; the engine refuses to
	// assign a rider without it, so the test supplies a recording stub.
	assigner := &stubDeliveryAssigner{}
	deps.SetDeliveryAssigner(assigner)
	svc := NewService(NewRepository(db), nil, deps, slog.Default())

	// ── Resources: one rider covering Lekki. Rider management lives in the
	// deliveries module, so the engine test writes the row it reads.
	rider := Rider{ID: uuid.New(), BusinessID: businessID, Name: "Bola", Phone: "+2348011111111"}
	if err := db.Exec(`INSERT INTO automation_riders (id, business_id, name, phone, zone_ids, zones, fee_minor, channel, is_active, is_available)
VALUES (?, ?, ?, ?, '[]'::jsonb, '["Lekki"]'::jsonb, ?, 'whatsapp', true, true)`,
		rider.ID, businessID, rider.Name, rider.Phone, 200000).Error; err != nil {
		t.Fatalf("create rider: %v", err)
	}
	if rider.ID == uuid.Nil {
		t.Fatal("rider id missing")
	}

	// ── Workflow CRUD.
	w, err := svc.CreateWorkflow(ctx, businessID, nil, CreateWorkflowInput{
		Name: "Order fulfilment", Graph: ptrGraph(graphFixture()),
	})
	if err != nil {
		t.Fatalf("create workflow: %v", err)
	}

	// Reload: graph must be persisted exactly.
	loaded, err := svc.GetWorkflow(ctx, businessID, w.ID)
	if err != nil {
		t.Fatalf("reload workflow: %v", err)
	}
	if len(loaded.Graph.Nodes) != 5 || len(loaded.Graph.Edges) != 4 {
		t.Fatalf("graph not persisted: %d nodes, %d edges", len(loaded.Graph.Nodes), len(loaded.Graph.Edges))
	}

	// ── Validation.
	val, err := svc.Validate(ctx, businessID, w.ID)
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	if !val.Valid {
		t.Fatalf("expected valid workflow, got %+v", val.Errors)
	}

	// ── Missing rider is a structured dependency error.
	otherBusiness := uuid.New()
	t.Cleanup(func() { cleanup(t, db, otherBusiness) })
	w2, err := svc.CreateWorkflow(ctx, otherBusiness, nil, CreateWorkflowInput{
		Name: "No rider", Graph: ptrGraph(graphFixture()),
	})
	if err != nil {
		t.Fatalf("create second workflow: %v", err)
	}
	val2, err := svc.Validate(ctx, otherBusiness, w2.ID)
	if err != nil {
		t.Fatalf("validate second: %v", err)
	}
	if val2.Valid || !hasCode(val2.Errors, "MISSING_RIDER_RESOURCE") {
		t.Fatalf("expected MISSING_RIDER_RESOURCE, got %+v", val2.Errors)
	}

	// ── Publishing creates an immutable version.
	published, res, err := svc.Publish(ctx, businessID, w.ID, nil)
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	if !res.Valid || published.Status != StatusActive || published.PublishedVersion == 0 {
		t.Fatalf("unexpected publish result: %+v", published)
	}

	// Editing the draft graph must not change the published version.
	edited := graphFixture()
	edited.Nodes[3].Config = map[string]any{"channel": "whatsapp", "template": "Order {order_number} is being prepared."}
	updated, err := svc.UpdateWorkflow(ctx, businessID, w.ID, UpdateWorkflowInput{
		Name:  strPtr("Order fulfilment v2"),
		Graph: &edited,
	})
	if err != nil {
		t.Fatalf("update draft: %v", err)
	}
	if updated.Version <= published.PublishedVersion {
		t.Fatalf("draft version should advance, got %d", updated.Version)
	}
	version, err := svc.GetPublishedVersionForTest(ctx, businessID, w.ID, published.PublishedVersion)
	if err != nil {
		t.Fatalf("load published version: %v", err)
	}
	if len(version.GraphData.Nodes) != 5 {
		t.Fatalf("published version mutated: %+v", version.GraphData)
	}

	// ── Order event → execution.
	order := paidOrder()
	order["zone"] = "Lekki"
	if err := svc.EmitEvent(ctx, businessID, "order.created", map[string]any{"order": order}, "e2e-"+businessID.String()); err != nil {
		t.Fatalf("emit event: %v", err)
	}

	list := waitForExecutions(t, svc, ctx, businessID, w.ID, 1)
	if len(list) != 1 {
		t.Fatalf("expected exactly one execution, got %d", len(list))
	}
	exec, err := svc.GetExecution(ctx, businessID, list[0].ID)
	if err != nil {
		t.Fatalf("get execution: %v", err)
	}
	if exec.Status != ExecutionCompleted {
		t.Fatalf("expected completed execution, got %s: %s", exec.Status, exec.Error)
	}
	if len(exec.NodeRuns) == 0 {
		t.Fatal("expected node executions to be persisted")
	}
	var riderNode *NodeExecution
	for i := range exec.NodeRuns {
		if exec.NodeRuns[i].NodeID == "d1" {
			riderNode = &exec.NodeRuns[i]
		}
	}
	if riderNode == nil || riderNode.Status != NodeCompleted {
		t.Fatalf("rider node did not complete: %+v", riderNode)
	}
	if assigner.calls != 1 {
		t.Fatalf("delivery assigner calls = %d, want 1", assigner.calls)
	}

	// ── Idempotency: the same dedupe key must not create a second execution.
	if err := svc.EmitEvent(ctx, businessID, "order.created", map[string]any{"order": order}, "e2e-"+businessID.String()); err != nil {
		t.Fatalf("emit duplicate: %v", err)
	}
	if _, err := svc.ProcessPendingEvents(ctx, 10); err != nil {
		t.Fatalf("process duplicate: %v", err)
	}
	_, totalAfter, err := svc.ListExecutions(ctx, businessID, w.ID, "", 10, 0)
	if err != nil {
		t.Fatalf("list after duplicate: %v", err)
	}
	if totalAfter != int64(len(list)) {
		t.Fatalf("duplicate event created another execution: %d -> %d", len(list), totalAfter)
	}

	// ── Test mode uses safe deps and never fails on missing channels.
	testExec, err := svc.Test(ctx, businessID, w.ID, nil)
	if err != nil {
		t.Fatalf("test workflow: %v", err)
	}
	if testExec.Status != ExecutionCompleted {
		t.Fatalf("expected test execution to complete, got %s: %s", testExec.Status, testExec.Error)
	}

	// ── Negative: execution fails when no rider serves the zone.
	orderBad := paidOrder()
	orderBad["zone"] = "Kano"
	badW, err := svc.CreateWorkflow(ctx, businessID, nil, CreateWorkflowInput{
		Name: "Bad zone", Graph: ptrGraph(Graph{
			Nodes: []GraphNode{
				{ID: "t1", Type: "trigger_order_placed", Category: "trigger", Label: "Order placed"},
				{ID: "d1", Type: "delivery_assign_rider", Category: "delivery", Label: "Assign rider"},
			},
			Edges: []GraphEdge{{ID: "e1", Source: "t1", Target: "d1"}},
		}),
	})
	if err != nil {
		t.Fatalf("create bad workflow: %v", err)
	}
	if _, _, err := svc.Publish(ctx, businessID, badW.ID, nil); err != nil {
		t.Fatalf("publish bad workflow: %v", err)
	}
	if err := svc.EmitEvent(ctx, businessID, "order.created", map[string]any{"order": orderBad}, "bad-"+businessID.String()); err != nil {
		t.Fatalf("emit bad event: %v", err)
	}
	badList := waitForExecutions(t, svc, ctx, businessID, badW.ID, 1)
	if len(badList) != 1 || badList[0].Status != ExecutionFailed {
		t.Fatalf("expected failed execution for unsupported zone, got %+v", badList)
	}
	if badList[0].Error == "" {
		t.Fatal("failed execution must record an error")
	}

	// ── Shipbubble adapter: connect against a mock API, quote, then book.
	mockShipbubble := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/shipping/wallet/balance":
			_, _ = rw.Write([]byte(`{"status":"success","data":{"balance":25000,"currency":"NGN"}}`))
		case "/shipping/fetch_rates":
			_, _ = rw.Write([]byte(`{"status":"success","data":{"request_token":"tok_live","couriers":[{"courier_id":"kwik","courier_name":"Kwik","service_code":"kwik","delivery_eta":"2-3 hours","currency":"NGN","total":1800}]}}`))
		case "/shipping/labels":
			_, _ = rw.Write([]byte(`{"status":"success","data":{"order_id":"SB-TEST-1","status":"pending","courier":{"name":"Kwik"},"tracking_url":"https://track.test/SB-TEST-1"}}`))
		default:
			rw.WriteHeader(http.StatusNotFound)
		}
	}))
	previousBase := shipbubbleAPIBase
	shipbubbleAPIBase = mockShipbubble.URL
	t.Cleanup(func() { shipbubbleAPIBase = previousBase; mockShipbubble.Close() })

	connectedProvider, err := svc.ConnectProvider(ctx, businessID, ProviderShipbubble, "", map[string]any{
		"api_token": "sb_test", "sender_address_code": 11, "receiver_address_code": 22, "category_id": 3,
	})
	if err != nil {
		t.Fatalf("connect shipbubble: %v", err)
	}
	if !connectedProvider.IsConnected {
		t.Fatal("shipbubble provider was not marked connected")
	}
	if _, message, err := svc.TestProvider(ctx, businessID, ProviderShipbubble); err != nil || !strings.Contains(message, "25000.00") {
		t.Fatalf("provider test: message=%q err=%v", message, err)
	}
	quotes, err := svc.RequestQuotes(ctx, businessID, "Lekki", 5000000)
	if err != nil {
		t.Fatalf("request shipbubble quotes: %v", err)
	}
	if len(quotes) != 1 || quotes[0].Provider != ProviderShipbubble || quotes[0].PriceMinor != 180000 {
		t.Fatalf("unexpected quotes: %+v", quotes)
	}
	booking, err := svc.BookDelivery(ctx, businessID, quotes[0].ID)
	if err != nil {
		t.Fatalf("book shipbubble delivery: %v", err)
	}
	if booking["provider_order_id"] != "SB-TEST-1" || booking["simulated"] != false {
		t.Fatalf("unexpected booking: %+v", booking)
	}
	// A quote minted for another business must be refused.
	if _, err := svc.BookDelivery(ctx, otherBusiness, quotes[0].ID); err == nil {
		t.Fatal("expected cross-business quote booking to fail")
	}

	// ── Cross-business isolation: another business cannot read this workflow.
	if _, err := svc.GetWorkflow(ctx, otherBusiness, w.ID); err == nil {
		t.Fatal("expected cross-business workflow access to fail")
	}

	_ = time.Now()
}

// GetPublishedVersionForTest exposes the immutable snapshot for assertions.
func (s *Service) GetPublishedVersionForTest(ctx context.Context, businessID, workflowID uuid.UUID, version int) (*WorkflowVersion, error) {
	v, err := s.repo.GetPublishedVersion(ctx, businessID, workflowID, version)
	if err != nil {
		return nil, err
	}
	if g, err := ParseGraph(v.Graph); err == nil {
		v.GraphData = g
	}
	return v, nil
}

// waitForExecutions drains the shared outbox until this workflow has the
// expected runs. The development API dispatcher also consumes the outbox, and
// earlier tests can leave events queued ahead of this test's event.
func waitForExecutions(t *testing.T, svc *Service, ctx context.Context, businessID, workflowID uuid.UUID, want int) []Execution {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := svc.ProcessPendingEvents(ctx, 500); err != nil {
			t.Fatalf("process events: %v", err)
		}
		list, _, err := svc.ListExecutions(ctx, businessID, workflowID, "", 20, 0)
		if err != nil {
			t.Fatalf("list executions: %v", err)
		}
		if len(list) >= want || time.Now().After(deadline) {
			return list
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func ptrGraph(g Graph) *Graph { return &g }
func strPtr(s string) *string { return &s }

// stubDeliveryAssigner stands in for the deliveries service so the workflow
// package can test rider assignment without the deliveries module.
type stubDeliveryAssigner struct {
	calls int
}

func (s *stubDeliveryAssigner) AssignForOrder(_ context.Context, businessID, orderID, riderID uuid.UUID, feeMinor int64, _ string) (map[string]any, error) {
	s.calls++
	return map[string]any{
		"delivery_id": uuid.NewString(), "order_id": orderID.String(),
		"rider_id": riderID.String(), "fee_minor": feeMinor, "delivery_status": "assigned",
	}, nil
}

func (s *stubDeliveryAssigner) CancelForOrder(_ context.Context, _, _ uuid.UUID) error { return nil }
