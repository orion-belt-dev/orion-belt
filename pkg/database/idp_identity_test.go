package database

import (
	"errors"
	"testing"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

func TestIdPIdentities(t *testing.T) {
	f := newFixture(t)
	bob := f.user(t, "identity-bob", false)
	bind := func(user *common.User, issuer, subject string) (bool, error) {
		return f.pg.BindIdPIdentity(f.ctx, user.ID, issuer, subject)
	}
	if bound, err := bind(f.alice, "https://idp", "s1"); err != nil || !bound {
		t.Fatalf("first bind = %v, %v", bound, err)
	}
	if bound, err := bind(f.alice, "https://idp", "s1"); err != nil || bound {
		t.Errorf("same bind again = %v, %v", bound, err)
	}
	if _, err := bind(f.alice, "https://idp", "s2"); !errors.Is(err, ErrIdentityBound) {
		t.Errorf("second subject for alice = %v", err)
	}
	if _, err := bind(bob, "https://idp", "s1"); !errors.Is(err, ErrIdentityBound) {
		t.Errorf("alice's subject for bob = %v", err)
	}
	if bound, err := bind(f.alice, "https://new-idp", "s9"); err != nil || !bound {
		t.Errorf("another issuer = %v, %v", bound, err)
	}
	if u, err := f.pg.GetUserByIdPIdentity(f.ctx, "https://idp", "s1"); err != nil || u.ID != f.alice.ID {
		t.Errorf("GetUserByIdPIdentity = %+v, %v", u, err)
	}
	if n, err := f.pg.UnbindIdPIdentities(f.ctx, f.alice.ID); err != nil || n != 2 {
		t.Errorf("unbind alice = %d, %v", n, err)
	}
	if _, err := f.pg.GetUserByIdPIdentity(f.ctx, "https://idp", "s1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("after unbind = %v", err)
	}
	_, _ = bind(f.alice, "https://idp", "s2")
	_, _ = bind(bob, "https://idp", "s1")
	if n, err := f.pg.UnbindIdPIdentities(f.ctx, ""); err != nil || n != 2 {
		t.Errorf("unbind everyone = %d, %v", n, err)
	}

	// Upgrading binds users whose subject the group poll already knows.
	if err := f.pg.PutIdPRefreshToken(f.ctx, &common.IdPRefreshToken{UserID: bob.ID, Issuer: "https://idp", Subject: "polled", Sealed: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pg.db.Exec(`DROP TABLE user_idp_identities`); err != nil {
		t.Fatal(err)
	}
	if err := f.pg.Migrate(f.ctx); err != nil {
		t.Fatal(err)
	}
	if u, err := f.pg.GetUserByIdPIdentity(f.ctx, "https://idp", "polled"); err != nil || u.ID != bob.ID {
		t.Errorf("seeded binding = %+v, %v", u, err)
	}
}
