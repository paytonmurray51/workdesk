package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func toolNames(t *testing.T, cs *mcp.ClientSession) map[string]*mcp.Tool {
	t.Helper()
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*mcp.Tool{}
	for _, x := range res.Tools {
		out[x.Name] = x
	}
	return out
}

func TestFinanceMCP(t *testing.T) {
	h := newBank(t)
	cs := mcpSession(t, h.harness, h.newToken("4", "Finance bot"))
	tools := toolNames(t, cs)
	for _, name := range []string{"finance_summary", "finance_next_payday", "finance_goal_vs_actual", "finance_upcoming_bills",
		"finance_transactions", "finance_debts", "finance_funds", "finance_get_plan"} {
		if x := tools[name]; x == nil || !x.Annotations.ReadOnlyHint {
			t.Fatalf("%s missing or not marked read-only", name)
		}
		if out, ok := callTool(t, cs, name, map[string]any{}); !ok {
			t.Fatalf("%s: %v", name, out)
		}
	}
	for _, name := range []string{"finance_update_plan", "finance_set_balances"} {
		if x := tools[name]; x == nil || x.Annotations.ReadOnlyHint || !strings.HasPrefix(x.Description, "WRITE:") {
			t.Fatalf("%s isn't labelled as a write", name)
		}
	}

	// Same numbers as the dashboard.
	s := h.finOK("GET", "", "")
	next, _ := callTool(t, cs, "finance_next_payday", map[string]any{})
	want, _ := json.Marshal(s.Next)
	got, _ := json.Marshal(next["next"])
	var a, b any
	json.Unmarshal(want, &a)
	json.Unmarshal(got, &b)
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	if string(x) != string(y) {
		t.Fatalf("MCP %s\nboard %s", y, x)
	}
	if out, _ := callTool(t, cs, "finance_upcoming_bills", map[string]any{"days": 14}); out["total_cents"] != float64(38500) {
		t.Fatalf("bills = %v", out)
	}

	plan, _ := callTool(t, cs, "finance_get_plan", map[string]any{})
	p := plan["plan"].(map[string]any)
	bills := p["bills"].([]any)
	p["bills"] = bills[1:]
	out, ok := callTool(t, cs, "finance_update_plan", map[string]any{"plan": p, "version": plan["version"]})
	if ok || !strings.Contains(out["error"].(string), "Internet") {
		t.Fatalf("silent removal: %v", out)
	}
	bills[0].(map[string]any)["cents"] = 8000
	p["bills"] = bills
	if out, ok = callTool(t, cs, "finance_update_plan", map[string]any{"plan": p, "version": plan["version"]}); !ok || out["version"] != float64(2) {
		t.Fatalf("update: %v", out)
	}
	if out, ok = callTool(t, cs, "finance_update_plan", map[string]any{"plan": p, "version": plan["version"]}); ok {
		t.Fatalf("stale version accepted: %v", out)
	}
	if out, ok = callTool(t, cs, "finance_set_balances", map[string]any{"balances": map[string]any{"bills": 123456}}); !ok ||
		out["period"].(map[string]any)["bills_cents"] != float64(123456) {
		t.Fatalf("balances: %v", out)
	}
	if out, ok = callTool(t, cs, "finance_sync", map[string]any{}); ok {
		t.Fatalf("sync without a bank: %v", out)
	}
}

func TestFinanceMCPNeedsTheBoard(t *testing.T) {
	h := newBank(t)
	_, tokens := h.oauthConnect("1", "2")
	cs := mcpSession(t, h.harness, tokens["access_token"].(string))
	for name := range toolNames(t, cs) {
		if strings.HasPrefix(name, "finance_") {
			t.Fatalf("%s offered to a connection without Finance", name)
		}
	}
	if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "finance_summary", Arguments: map[string]any{}}); err == nil {
		t.Fatal("finance_summary answered")
	}
}
