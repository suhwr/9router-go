package auth

import (
	"testing"
	"time"
)

func TestBeginLoginCountsGuessesStillBeingChecked(t *testing.T) {
	ResetLoginLimiter()
	t.Cleanup(ResetLoginLimiter)
	var finish []func()
	for i := range maxLoginFailsBeforeLock {
		done, _, ok := BeginLogin("203.0.113.9")
		if !ok {
			t.Fatalf("guess %d was refused before the limit", i+1)
		}
		finish = append(finish, done)
	}
	if _, retryAfter, ok := BeginLogin("203.0.113.9"); ok || retryAfter < 1 {
		t.Fatalf("a guess beyond the limit was admitted (retryAfter %d)", retryAfter)
	}
	if done, _, ok := BeginLogin("203.0.113.10"); !ok {
		t.Fatal("another client was refused")
	} else {
		done()
	}
	for _, done := range finish {
		done()
		done() // a second call must not free a slot twice
	}
	if _, _, ok := BeginLogin("203.0.113.9"); !ok {
		t.Fatal("finished guesses still block the client")
	}
}

func TestBeginLoginBoundsTheWholeGateway(t *testing.T) {
	ResetLoginLimiter()
	t.Cleanup(ResetLoginLimiter)
	admitted := 0
	for i := range 10 * maxConcurrentLogins {
		if _, _, ok := BeginLogin(time.Duration(i).String()); ok {
			admitted++
		}
	}
	if admitted != maxConcurrentLogins {
		t.Fatalf("%d logins were admitted at once, want %d", admitted, maxConcurrentLogins)
	}
}

// One address per guess is free with IPv6, where a customer gets a whole /64.
func TestLoginLockoutCoversAnIPv6Network(t *testing.T) {
	ResetLoginLimiter()
	t.Cleanup(ResetLoginLimiter)
	for _, ip := range []string{"2001:db8:1:2::1", "2001:db8:1:2::2", "2001:db8:1:2:3::4", "2001:db8:1:2::5", "2001:db8:1:2:ffff::6"} {
		RecordLoginFail(ip)
	}
	if locked, _ := LoginLocked("2001:db8:1:2::99"); !locked {
		t.Error("a new address in the same /64 is not locked")
	}
	if locked, _ := LoginLocked("2001:db8:1:3::1"); locked {
		t.Error("a different /64 is locked")
	}
}

// Each Argon2id run takes 64 MiB, so the number running at once is the amount
// of memory a stranger can claim.
func TestPasswordChecksShareABoundedNumberOfSlots(t *testing.T) {
	stored, err := HashPassword("correct-horse-battery")
	if err != nil {
		t.Fatal(err)
	}
	for range cap(kdfSlots) {
		kdfSlots <- struct{}{}
	}
	result := make(chan bool, 1)
	go func() { result <- VerifyPassword("correct-horse-battery", stored) }()
	select {
	case <-result:
		t.Error("a password check ran although every slot was taken")
	case <-time.After(700 * time.Millisecond):
	}
	for range cap(kdfSlots) {
		<-kdfSlots
	}
	select {
	case ok := <-result:
		if !ok {
			t.Error("the right password was refused")
		}
	case <-time.After(20 * time.Second):
		t.Error("the waiting check never ran")
	}
}
