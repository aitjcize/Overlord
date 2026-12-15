// Copyright 2023 The Overlord Authors
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package overlord

import (
	"context"
	"strings"
	"testing"
)

func openTestJWTAuth(t *testing.T, path string) *JWTAuth {
	t.Helper()
	auth, err := NewJWTAuth(&JWTConfig{DBPath: path})
	if err != nil {
		t.Fatal(err)
	}
	db, err := auth.dbManager.db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return auth
}

func TestJWTAuthUpgradesLegacyKeyOnce(t *testing.T) {
	ovl, cleanup := setupTestOverlord(t)
	defer cleanup()
	oldKey := ovl.dbManager.GetJWTSecret()
	oldToken, err := loginAs(ovl.registerRoutes(), testUsername)
	if err != nil || oldToken == "" {
		t.Fatalf("login before upgrade failed: %v", err)
	}

	// Recreate the pre-upgrade schema, keeping the key and existing accounts.
	if err := ovl.dbManager.db.Exec("ALTER TABLE jwt_secrets DROP COLUMN version").Error; err != nil {
		t.Fatal(err)
	}
	// A second server may have already read the old key before the first rotates it.
	pending := NewDatabaseManager(ovl.dbPath)
	if err := pending.Connect(); err != nil {
		t.Fatal(err)
	}
	db, err := pending.db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	upgraded := openTestJWTAuth(t, ovl.dbPath)
	newKey := upgraded.dbManager.GetJWTSecret()
	if newKey == "" || newKey == oldKey {
		t.Fatal("first startup did not rotate the legacy key")
	}
	if _, err := upgraded.VerifyToken(oldToken); err == nil {
		t.Fatal("pre-upgrade session still valid")
	}
	if err := pending.upgradeJWTSecret(); err != nil {
		t.Fatal(err)
	}
	if pending.GetJWTSecret() != newKey {
		t.Fatal("servers did not converge on the same upgraded key")
	}

	newToken, err := loginAs(ovl.registerRoutes(), testUsername)
	if err != nil || newToken == "" {
		t.Fatalf("login after upgrade failed: %v", err)
	}
	restarted := openTestJWTAuth(t, ovl.dbPath)
	if restarted.dbManager.GetJWTSecret() != newKey {
		t.Fatal("subsequent startup rotated the key again")
	}
	if _, err := restarted.VerifyToken(newToken); err != nil {
		t.Fatalf("post-upgrade session lost on restart: %v", err)
	}
}

func TestJWTAuthReloadsSigningKey(t *testing.T) {
	ovl, cleanup := setupTestOverlord(t)
	defer cleanup()

	// Log in through the normal router, which opens its own database connection.
	token, err := loginAs(ovl.registerRoutes(), testUsername)
	if err != nil || token == "" {
		t.Fatalf("login failed: %v", err)
	}

	auth := openTestJWTAuth(t, ovl.dbPath)
	if key := auth.dbManager.GetJWTSecret(); key == "" || key != ovl.dbManager.GetJWTSecret() {
		t.Fatal("authentication did not load the persisted signing key")
	}
	if _, err := auth.VerifyToken(token); err != nil {
		t.Fatalf("valid session lost on restart: %v", err)
	}
	if err := ovl.dbManager.RegenerateJWTSecret(); err != nil {
		t.Fatal(err)
	}
	restarted := openTestJWTAuth(t, ovl.dbPath)
	if restarted.dbManager.GetJWTSecret() != ovl.dbManager.GetJWTSecret() {
		t.Fatal("manual rotation did not persist the new signing key")
	}
	if _, err := restarted.VerifyToken(token); err == nil {
		t.Fatal("session still valid after key rotation and restart")
	}
}

func TestJWTAuthRequiresSigningKey(t *testing.T) {
	for _, tc := range []struct {
		name string
		key  *JWTSecret
	}{
		{"missing", nil},
		{"empty", &JWTSecret{}},
		{"blank", &JWTSecret{Secret: strings.Repeat(" ", 64)}},
		{"zeroed", &JWTSecret{Secret: strings.Repeat("\x00", 64)}},
		{"short", &JWTSecret{Secret: strings.Repeat("x", 31)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dm, cleanup := setupTestDatabaseManager(t)
			defer cleanup()
			if tc.key != nil {
				if err := dm.db.Create(tc.key).Error; err != nil {
					t.Fatal(err)
				}
			}
			auth, err := NewJWTAuth(&JWTConfig{DBPath: dm.dbPath})
			if err == nil || auth != nil {
				t.Fatal("authentication started without a usable signing key")
			}
		})
	}
}

// Test getting a user from the context
func TestGetUserFromContext(t *testing.T) {
	// Test case: user in context
	ctx := context.WithValue(context.Background(), userContextKey, "testuser")
	username, ok := GetUserFromContext(ctx)
	if !ok {
		t.Error("Expected GetUserFromContext to return true, got false")
	}
	if username != "testuser" {
		t.Errorf("Expected username 'testuser', got '%s'", username)
	}

	// Test case: no user in context
	ctx = context.Background()
	username, ok = GetUserFromContext(ctx)
	if ok {
		t.Error("Expected GetUserFromContext to return false, got true")
	}
	if username != "" {
		t.Errorf("Expected empty username, got '%s'", username)
	}
}

// Test getting admin status from the context
func TestGetAdminStatusFromContext(t *testing.T) {
	// Test case: admin user
	ctx := context.WithValue(context.Background(), adminStatusContextKey, true)
	isAdmin, ok := GetAdminStatusFromContext(ctx)
	if !ok {
		t.Error("Expected GetAdminStatusFromContext to return true, got false")
	}
	if !isAdmin {
		t.Error("Expected admin status to be true, got false")
	}

	// Test case: non-admin user
	ctx = context.Background()
	isAdmin, ok = GetAdminStatusFromContext(ctx)
	if ok {
		t.Error("Expected GetAdminStatusFromContext to return false, got true")
	}
	if isAdmin {
		t.Error("Expected admin status to be false, got true")
	}
}
