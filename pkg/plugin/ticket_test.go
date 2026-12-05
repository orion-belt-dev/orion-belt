package plugin

import (
	"context"
	"testing"
)

type ticketingPlugin struct {
	fakeHookPlugin
	rec TicketRecorder
}

func (p *ticketingPlugin) SetTicketRecorder(rec TicketRecorder) { p.rec = rec }

func TestManagerSetTicketRecorder(t *testing.T) {
	m := newTestManager(t)
	tp := &ticketingPlugin{fakeHookPlugin: fakeHookPlugin{name: "tickets"}}
	if err := m.Register(tp); err != nil {
		t.Fatal(err)
	}
	if err := m.Register(&fakeHookPlugin{name: "plain"}); err != nil {
		t.Fatal(err)
	}
	var got string
	m.SetTicketRecorder(func(_ context.Context, id, ref string) (bool, error) {
		got = id + ":" + ref
		return true, nil
	})
	if tp.rec == nil {
		t.Fatal("ticket plugin got no recorder")
	}
	if ok, err := tp.rec(context.Background(), "r1", "OPS-1"); !ok || err != nil || got != "r1:OPS-1" {
		t.Fatalf("recorder call = %v %v %q", ok, err, got)
	}
}
