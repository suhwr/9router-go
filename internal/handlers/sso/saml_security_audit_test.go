package sso

import (
	"testing"
	"time"
)

func TestClaimSAMLAssertionIDRejectsReplay(t *testing.T) {
	id := "_audit-replay-assertion-" + time.Now().Format("150405.000000000")
	exp := time.Now().UTC().Add(5 * time.Minute)

	if !claimSAMLAssertionID(id, exp) {
		t.Fatal("first assertion ID claim was rejected")
	}
	if claimSAMLAssertionID(id, exp) {
		t.Fatal("replayed SAML assertion ID was accepted")
	}
	if claimSAMLAssertionID("", exp) {
		t.Fatal("empty SAML assertion ID was accepted")
	}
}
