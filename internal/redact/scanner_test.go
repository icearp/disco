package redact_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/pkoukk/tiktoken-go"

	"github.com/icearp/disco/internal/redact"
)

// madeUpToken returns text in the form of a GitHub personal access token: the prefix
// and 36 characters, here the first hex digits of a hash. It is built here, and not
// written out, so that no scanner of this repository takes it for a real one.
func madeUpToken() string {
	digest := sha256.Sum256([]byte("a made-up token for the tests of disco"))
	return "ghp_" + hex.EncodeToString(digest[:])[:36]
}

// The scanner finds a secret in the JSON of a record and names the rule that matched.
// docs/architecture.md, change rule 6: "The core runs a secret scanner over each
// record's properties and tags".
func TestAScannerFindsAPlantedToken(t *testing.T) {
	t.Parallel()
	scanner, err := redact.NewScanner()
	if err != nil {
		t.Fatalf("NewScanner: %v", err)
	}
	token := madeUpToken()

	got := scanner.Find(`{"Arn":"arn:aws:lambda:us-east-1:123456789012:function:orders","Token":"` + token + `"}`)

	want := []redact.Finding{{Rule: "github-pat", Secret: token}}
	if !slices.Equal(got, want) {
		t.Errorf("Find gave %d findings, want one of the rule github-pat with the planted token", len(got))
	}
}

// Text with identifiers and no secret gives no finding.
func TestAScannerFindsNothingWhereNoSecretIs(t *testing.T) {
	t.Parallel()
	scanner, err := redact.NewScanner()
	if err != nil {
		t.Fatalf("NewScanner: %v", err)
	}

	got := scanner.Find(`{"Arn":"arn:aws:lambda:us-east-1:123456789012:function:orders","Runtime":"provided.al2023"}`)

	if got != nil {
		t.Errorf("Find gave %d findings, want nil", len(got))
	}
}

// Text from the account cannot switch the scanner off. Betterleaks leaves out a match on
// a line that holds "gitleaks:allow" or "betterleaks:allow", which a person writes in
// source code to pass a known match. In a record that text would be a tag's value or a
// description, and a record handed over whole is one line.
func TestAnAllowCommentInTheTextHidesNothing(t *testing.T) {
	t.Parallel()
	scanner, err := redact.NewScanner()
	if err != nil {
		t.Fatalf("NewScanner: %v", err)
	}
	token := madeUpToken()
	want := []redact.Finding{{Rule: "github-pat", Secret: token}}

	for _, comment := range []string{"gitleaks:allow", "betterleaks:allow"} {
		got := scanner.Find(`{"Tags":{"note":"` + comment + `"},"Token":"` + token + `"}`)

		if !slices.Equal(got, want) {
			t.Errorf("with %q in the text, Find gave %d findings, want the planted token", comment, len(got))
		}
	}
}

// The scanner does not decode base64 text, so a token inside it is not found.
// docs/architecture.md, under the EC2 user data: "the secret scanner, Betterleaks, does
// not decode base64 text".
func TestAScannerDoesNotDecodeBase64(t *testing.T) {
	t.Parallel()
	scanner, err := redact.NewScanner()
	if err != nil {
		t.Fatalf("NewScanner: %v", err)
	}
	script := "#!/bin/bash\nexport GITHUB_TOKEN=" + madeUpToken() + "\n"

	got := scanner.Find(`{"UserData":"` + base64.StdEncoding.EncodeToString([]byte(script)) + `"}`)

	if got != nil {
		t.Errorf("Find gave %d findings in base64 text, want nil", len(got))
	}
}

// One scanner serves several goroutines at once. The race detector is what fails here
// when it does not.
func TestAScannerServesGoroutinesTogether(t *testing.T) {
	t.Parallel()
	scanner, err := redact.NewScanner()
	if err != nil {
		t.Fatalf("NewScanner: %v", err)
	}
	token := madeUpToken()
	want := []redact.Finding{{Rule: "github-pat", Secret: token}}

	var scans sync.WaitGroup
	for range 8 {
		scans.Go(func() {
			for range 20 {
				if got := scanner.Find(`{"Token":"` + token + `"}`); !slices.Equal(got, want) {
					t.Errorf("Find gave %d findings, want the planted token", len(got))
				}
			}
		})
	}
	scans.Wait()
}

// Scanners made and used in several goroutines at once do not disturb one another. The
// race detector is what fails here when they do. The text is one that the rule
// generic-api-key matches, because the filter of that rule uses the tokenizer, and
// Betterleaks sets a variable that every detector shares before it loads the tokenizer.
func TestScannersAreMadeAndUsedTogether(t *testing.T) {
	t.Parallel()
	digest := sha256.Sum256([]byte("a made-up key for the tests of disco"))
	key := hex.EncodeToString(digest[:])
	want := []redact.Finding{{Rule: "generic-api-key", Secret: key}}

	var scans sync.WaitGroup
	for range 4 {
		scans.Go(func() {
			scanner, err := redact.NewScanner()
			if err != nil {
				t.Errorf("NewScanner: %v", err)
				return
			}
			if got := scanner.Find("SERVICE_API_KEY=" + key); !slices.Equal(got, want) {
				t.Errorf("Find gave %d findings, want the made-up key under the rule generic-api-key", len(got))
			}
		})
	}
	scans.Wait()
}

// A scanner is not made without the tokenizer: Betterleaks would go on without it, and
// the rules whose filters use it would keep matches that those filters drop.
func TestNoScannerWithoutTheTokenizer(t *testing.T) {
	t.Parallel()
	err := redact.LoadTokenizer(func() *tiktoken.Tiktoken { return nil })
	if !errors.Is(err, redact.ErrNoTokenizer) {
		t.Errorf("a tokenizer that did not load gave the error %v, want redact.ErrNoTokenizer", err)
	}
	if err := redact.LoadTokenizer(func() *tiktoken.Tiktoken { return new(tiktoken.Tiktoken) }); err != nil {
		t.Errorf("a tokenizer that loaded gave the error %v, want none", err)
	}
}
