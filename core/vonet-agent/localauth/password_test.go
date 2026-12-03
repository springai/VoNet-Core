package localauth

import "testing"

func TestPasswordHashRoundTrip(t *testing.T) {
	hash, err := HashPassword("admin-password")
	if err != nil {
		t.Fatal(err)
	}
	if hash == "admin-password" {
		t.Fatal("password was stored in plaintext")
	}
	if !VerifyPassword(hash, "admin-password") {
		t.Fatal("valid password was rejected")
	}
	if VerifyPassword(hash, "wrong-password") {
		t.Fatal("invalid password was accepted")
	}
}
