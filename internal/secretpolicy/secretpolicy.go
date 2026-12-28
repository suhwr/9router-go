// Package secretpolicy decides whether an operator-supplied secret is strong
// enough to protect the gateway. It has no dependencies on the rest of the
// project so configuration, handlers and the command line can share one rule.
package secretpolicy

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// MinPasswordLength applies to every newly chosen dashboard password.
	MinPasswordLength = 12
	// MinSigningSecretLength is 128 bits written as hex.
	MinSigningSecretLength = 32

	minDistinctPassword = 5
	minDistinctSecret   = 8
)

// placeholderPattern matches values copied from a template instead of chosen.
var placeholderPattern = regexp.MustCompile(`change[-_ ]?me|replace[-_ ]?(me|this)|your[-_ ]?(secret|password|key)|place[-_ ]?holder|long[-_ ]random[-_ ]secret`)

// commonPattern matches passwords made only of words that open every guessing
// list, however often they are repeated.
var commonPattern = regexp.MustCompile(`^(?:password|passwd|pass|admin|administrator|root|user|login|welcome|letmein|changeme|secret|default|router|gateway|qwerty|qwertyuiop|uiop|asdfghjkl|asdfgh|asdf|zxcvbnm|zxcvbn|iloveyou|dragon|monkey|sunshine|master|test|guest|dashboard|localhost|abc|abcdef|abcdefgh|abcdefghijkl|rahasia|sayang|indonesia|bismillah)+$`)

var leet = strings.NewReplacer("@", "a", "4", "a", "3", "e", "1", "i", "!", "i", "0", "o", "$", "s", "5", "s", "7", "t")

// CheckPassword returns a message fit for the operator when the password is
// too easy to guess.
func CheckPassword(password string) error {
	if utf8.RuneCountInString(password) < MinPasswordLength {
		return fmt.Errorf("Password must be at least %d characters", MinPasswordLength)
	}
	if distinct(password) < minDistinctPassword {
		return errors.New("Password repeats the same few characters; choose one that is harder to guess")
	}
	if strings.IndexFunc(password, func(r rune) bool { return !unicode.IsDigit(r) }) < 0 {
		return errors.New("Password must not be only digits")
	}
	lower := strings.ToLower(password)
	if placeholderPattern.MatchString(lower) || commonPattern.MatchString(lettersOf(lower)) {
		return errors.New("Password is on every guessing list; choose one that is harder to guess")
	}
	return nil
}

// CheckSigningSecret reports why a value cannot be used to sign sessions.
func CheckSigningSecret(secret string) error {
	switch {
	case placeholderPattern.MatchString(strings.ToLower(secret)):
		return errors.New("it is a template placeholder")
	case len(secret) < MinSigningSecretLength:
		return fmt.Errorf("it is shorter than %d characters", MinSigningSecretLength)
	case distinct(secret) < minDistinctSecret:
		return errors.New("it repeats the same few characters")
	}
	return nil
}

func distinct(s string) int {
	seen := map[rune]struct{}{}
	for _, r := range s {
		seen[r] = struct{}{}
	}
	return len(seen)
}

// lettersOf drops the digits and symbols people append to a word, then undoes
// the usual letter substitutions inside it.
func lettersOf(lower string) string {
	core := strings.TrimFunc(lower, func(r rune) bool { return !unicode.IsLetter(r) })
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) {
			return r
		}
		return -1
	}, leet.Replace(core))
}
