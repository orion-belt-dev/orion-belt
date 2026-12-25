package api

import (
	"os"
	"testing"
	"time"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

// A recording that cannot be written when a web session ends is on record.
func TestTerminalWS_LostRecordingIsAudited(t *testing.T) {
	e := newEnv(t, nil)
	dir := e.recorder.GetRecordingStoragePath()
	e.withAgentBridge(func(string, []byte) (string, uint32) { return "", 0 })
	e.grant(e.alice, "root")
	conn, _, err := e.dialWS("/api/v1/terminal/ws?machine="+e.machine.Name+"&user=root", e.aliceKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	for deadline := time.Now().Add(5 * time.Second); !e.audited(common.ActionRecordingFailed); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("lost recording not audited")
		}
	}
}
