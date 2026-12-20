package database

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/orion-belt-dev/orion-belt/pkg/common"
)

func TestIdPRefreshTokenVersions(t *testing.T) {
	store := openTestPostgres(t)
	ctx := context.Background()
	u := common.NewUser("alice", "alice@example.com", "", false)
	if err := store.CreateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	tok := &common.IdPRefreshToken{UserID: u.ID, Issuer: "https://idp", Subject: "sub-1", Sealed: []byte("one")}
	if err := store.PutIdPRefreshToken(ctx, tok); err != nil {
		t.Fatal(err)
	}
	if tok.Version != 1 {
		t.Fatalf("version = %d", tok.Version)
	}
	list, err := store.ListIdPRefreshTokens(ctx)
	if err != nil || len(list) != 1 || string(list[0].Sealed) != "one" || list[0].PolledAt != nil || list[0].Subject != "sub-1" {
		t.Fatalf("list = %+v, %v", list, err)
	}

	// Recording a poll without a new token keeps the version.
	now := time.Now().UTC().Truncate(time.Second)
	if ok, err := store.UpdateIdPRefreshToken(ctx, u.ID, 1, nil, now); !ok || err != nil {
		t.Fatalf("mark polled: %v %v", ok, err)
	}
	list, _ = store.ListIdPRefreshTokens(ctx)
	if list[0].Version != 1 || list[0].PolledAt == nil || !list[0].PolledAt.Equal(now) || string(list[0].Sealed) != "one" {
		t.Fatalf("after mark = %+v", list[0])
	}
	// A rotated token moves the version on.
	if ok, err := store.UpdateIdPRefreshToken(ctx, u.ID, 1, []byte("two"), now); !ok || err != nil {
		t.Fatalf("rotate: %v %v", ok, err)
	}
	// A sign-in in between wins over a poll that read the old version.
	if err := store.PutIdPRefreshToken(ctx, tok); err != nil || tok.Version != 3 {
		t.Fatalf("put again: v%d %v", tok.Version, err)
	}
	if ok, _ := store.UpdateIdPRefreshToken(ctx, u.ID, 2, []byte("stale"), now); ok {
		t.Fatal("stale update applied")
	}
	if ok, _ := store.DeleteIdPRefreshToken(ctx, u.ID, 2); ok {
		t.Fatal("stale delete applied")
	}
	if ok, err := store.DeleteIdPRefreshToken(ctx, u.ID, 3); !ok || err != nil {
		t.Fatalf("delete: %v %v", ok, err)
	}
	if list, _ := store.ListIdPRefreshTokens(ctx); len(list) != 0 {
		t.Fatalf("left = %+v", list)
	}

	// Deleting the user takes the token with it.
	_ = store.PutIdPRefreshToken(ctx, tok)
	if err := store.DeleteUser(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := store.ListIdPRefreshTokens(ctx); len(list) != 0 {
		t.Fatalf("token outlived its user: %+v", list)
	}
}

func TestIdPPollLockIsExclusive(t *testing.T) {
	store := openTestPostgres(t)
	ctx := context.Background()
	var inner atomic.Bool
	ran, err := store.WithIdPPollLock(ctx, func(ctx context.Context) error {
		again, err := store.WithIdPPollLock(ctx, func(context.Context) error {
			inner.Store(true)
			return nil
		})
		if again || err != nil {
			t.Errorf("second holder: ran=%v err=%v", again, err)
		}
		return nil
	})
	if !ran || err != nil || inner.Load() {
		t.Fatalf("ran=%v err=%v inner=%v", ran, err, inner.Load())
	}
	// Released: the next round runs, and its error comes back.
	boom := errors.New("boom")
	if ran, err := store.WithIdPPollLock(ctx, func(context.Context) error { return boom }); !ran || !errors.Is(err, boom) {
		t.Fatalf("after release: ran=%v err=%v", ran, err)
	}
	// A cancelled round still releases the lock.
	cctx, cancel := context.WithCancel(ctx)
	_, _ = store.WithIdPPollLock(cctx, func(context.Context) error { cancel(); return nil })
	if ran, _ := store.WithIdPPollLock(ctx, func(context.Context) error { return nil }); !ran {
		t.Fatal("lock not released after a cancelled round")
	}
}
