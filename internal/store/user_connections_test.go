package store

import (
	"context"
	"testing"
	"time"
)

func TestUserConnectionsCRUD(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if err := s.CreateUser(ctx, &User{ID: "alice", Name: "alice", Role: "member"}); err != nil {
		t.Fatal(err)
	}
	exp := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	if err := s.PutUserConnection(ctx, &UserConnection{UserID: "alice", Provider: "google",
		Account: "a@example.com", Scopes: "x y", RefreshToken: []byte("R1"), AccessToken: []byte("A1"),
		ExpiresAt: &exp}); err != nil {
		t.Fatal(err)
	}
	c, err := s.GetUserConnection(ctx, "alice", "google")
	if err != nil || string(c.RefreshToken) != "R1" || c.Settings != "{}" || c.ExpiresAt == nil {
		t.Fatalf("get = %+v err=%v", c, err)
	}
	if err := s.SetUserConnectionSettings(ctx, "alice", "google", `{"folder":"F"}`); err != nil {
		t.Fatal(err)
	}
	// Reconnect without a new refresh token keeps the old one and the settings.
	if err := s.PutUserConnection(ctx, &UserConnection{UserID: "alice", Provider: "google",
		Account: "a@example.com", Scopes: "x y z", AccessToken: []byte("A2")}); err != nil {
		t.Fatal(err)
	}
	c, _ = s.GetUserConnection(ctx, "alice", "google")
	if string(c.RefreshToken) != "R1" || string(c.AccessToken) != "A2" || c.Settings != `{"folder":"F"}` || c.Scopes != "x y z" {
		t.Fatalf("after reconnect = %+v", c)
	}
	if err := s.UpdateUserConnectionAccess(ctx, "alice", "google", []byte("A3"), exp); err != nil {
		t.Fatal(err)
	}
	list, _ := s.ListUserConnections(ctx, "alice")
	if len(list) != 1 || string(list[0].AccessToken) != "A3" {
		t.Fatalf("list = %+v", list)
	}
	if err := s.DeleteUserConnection(ctx, "alice", "google"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetUserConnection(ctx, "alice", "google"); err != ErrNotFound {
		t.Fatalf("after delete: %v", err)
	}
}
