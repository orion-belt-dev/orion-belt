package api

import (
	"testing"
)

func TestSetupStatus_OperatorsOnly(t *testing.T) {
	e := newEnv(t, nil)
	e.expect(e.do("GET", "/api/v1/setup/status", e.aliceKey, nil), 403)
	e.expect(e.do("GET", "/api/v1/setup/status", e.operatorKey, nil), 200)
	e.expect(e.do("GET", "/api/v1/setup/status", e.adminKey, nil), 200)
}
