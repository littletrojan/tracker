package store

import "testing"

// A "migrate to 4.x" column means the 3.x fix shipped and the 4.x port has not.
// Before ShippedFor this was one boolean applied to every line, so attaching such
// a ticket to a 4.x release reported it COMPLETE with zero 4.x work done.
func TestDeliversForIsPerProductLine(t *testing.T) {
	c := Column{ID: "migrate4x", Label: "In progress (migrate to 4.x)", ShippedFor: []string{"agent-3.x"}}

	if !c.DeliversFor("agent-3.x") {
		t.Error("migrate4x must count as delivered for agent-3.x — the 3.x fix has shipped")
	}
	if c.DeliversFor("agent-4.x") {
		t.Error("migrate4x must NOT count as delivered for agent-4.x — the port is the outstanding work")
	}
	if c.DeliversFor("logserver") {
		t.Error("a line that is not named must not be counted")
	}
}

// A column stored before ShippedFor existed keeps its old meaning, so upgrading
// never silently changes a workspace's release figures.
func TestLegacyShippedBoolStillMeansEveryLine(t *testing.T) {
	c := Column{ID: "migrate4x", Shipped: true}
	for _, line := range []string{"agent-3.x", "agent-4.x", "anything"} {
		if !c.DeliversFor(line) {
			t.Errorf("legacy shipped:true must deliver for %q", line)
		}
	}
}

// An ordinary column delivers for nothing; only Done (handled by the caller) and
// an explicitly marked column do.
func TestPlainColumnDeliversForNothing(t *testing.T) {
	c := Column{ID: "doing"}
	if c.DeliversFor("agent-3.x") {
		t.Error("a plain column must not count as delivered")
	}
}
