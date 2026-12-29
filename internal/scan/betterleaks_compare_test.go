//go:build betterleaks_default

package scan

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"sort"
	"strings"
	"testing"
)

type betterleaksRuleTest struct {
	RuleID     string            `json:"rule_id"`
	Name       string            `json:"name"`
	Mode       string            `json:"mode,omitempty"`
	Input      string            `json:"input"`
	Attributes map[string]string `json:"attributes,omitempty"`
}

type betterleaksInputFile struct {
	Version string                `json:"version"`
	Tests   []betterleaksRuleTest `json:"tests"`
}

type betterleaksFound struct {
	RuleID      string `json:"rule_id"`
	ValueSHA256 string `json:"value_sha256"`
}

type betterleaksExpectedFile struct {
	BetterleaksVersion string                        `json:"betterleaks_version"`
	Cases              map[string][]betterleaksFound `json:"cases"`
}

type betterleaksDiff struct {
	Test        string
	RuleID      string
	OnlyIn      string // "ours" or "betterleaks"
	ValueSHA256 string
}

// knownBetterleaksDiffs lists the differences from betterleaks v2.0.3 that are
// allowed, each with its reason. A difference not listed here fails
// TestBetterleaksMatchesTheExpectedFindings. The values are SHA-256 digests
// of the secret values, as in betterleaks/expected.json.
var knownBetterleaksDiffs = func() map[betterleaksDiff]string {
	// tokenRatio is bound to 0 in the imported rule set (design 20.8.8), so a
	// filter `entropy(...) < N || tokenRatio(...) >= 2.5` keeps the matches
	// that betterleaks itself drops after a tokenRatio of 2.5 or more.
	const tokenRatio = "tokenRatio is always 0 in the imported rule set (design 20.8.8), so this rule's filter does not drop the finding"
	return map[betterleaksDiff]string{
		{Test: "airtable-oauth-token/false positive 1", RuleID: "generic-api-key", OnlyIn: "ours", ValueSHA256: "dfece90ac0e7f8cdb2823683cf740f30742ad10108be4c1a11b1ff8c8c284e08"}:                 tokenRatio,
		{Test: "apollo-api-key.1/false positive 2", RuleID: "apollo-api-key.1", OnlyIn: "ours", ValueSHA256: "f69f9b70d1c9a5442258ca76f8b0a7a45fcb4e31c36141b6357ec591328b0624"}:                    tokenRatio,
		{Test: "auth0-domain.1/false positive 2", RuleID: "generic-api-key", OnlyIn: "ours", ValueSHA256: "2da1c74ac88708f5575f93483f7e03be5e0e5bb205424584959f3c8c73c90029"}:                       tokenRatio,
		{Test: "auth0-domain.1/false positive 3", RuleID: "generic-api-key", OnlyIn: "ours", ValueSHA256: "507468af3f2ecbbf55cce3f0580182e89626da415b15b8f8f13505ee262eacc0"}:                       tokenRatio,
		{Test: "auth0-domain.1/true positive 1", RuleID: "generic-api-key", OnlyIn: "ours", ValueSHA256: "62eacd115974dc5331e07248fd05783b7ed2a39efc57fb9e8a676c054ec8b54d"}:                        tokenRatio,
		{Test: "auth0-domain.1/true positive 2", RuleID: "generic-api-key", OnlyIn: "ours", ValueSHA256: "ebb490648688b6a742b9165be4fd23d6b46bdb13a537eb2fe1a0a20fdb285ff2"}:                        tokenRatio,
		{Test: "aws-access-token/Placeholder", RuleID: "generic-api-key", OnlyIn: "ours", ValueSHA256: "1a5d44a2dca19669d72edf4c4f1c27c4c1ca4b4408fbb17f6ce4ad452d78ddb3"}:                          tokenRatio,
		{Test: "dropbox-api-token-identifier/Python client", RuleID: "generic-api-key", OnlyIn: "ours", ValueSHA256: "3ff0f51d5199030246c5c429cb4b0890c56d57a80c9b58a6d4f5e290ef03685a"}:            tokenRatio,
		{Test: "dropbox-api-token-identifier/camel case", RuleID: "generic-api-key", OnlyIn: "ours", ValueSHA256: "3ff0f51d5199030246c5c429cb4b0890c56d57a80c9b58a6d4f5e290ef03685a"}:               tokenRatio,
		{Test: "dropbox-api-token-identifier/short name", RuleID: "generic-api-key", OnlyIn: "ours", ValueSHA256: "3ff0f51d5199030246c5c429cb4b0890c56d57a80c9b58a6d4f5e290ef03685a"}:               tokenRatio,
		{Test: "dropbox-api-token/app key", RuleID: "generic-api-key", OnlyIn: "ours", ValueSHA256: "3ff0f51d5199030246c5c429cb4b0890c56d57a80c9b58a6d4f5e290ef03685a"}:                             tokenRatio,
		{Test: "dropbox-api-token/app key in client", RuleID: "generic-api-key", OnlyIn: "ours", ValueSHA256: "3ff0f51d5199030246c5c429cb4b0890c56d57a80c9b58a6d4f5e290ef03685a"}:                   tokenRatio,
		{Test: "endorlabs-api-secret/Wrong secret prefix", RuleID: "generic-api-key", OnlyIn: "ours", ValueSHA256: "6d6bfe15f5e736caeb152070aa5e58ab33f82ad89ccdfb17b66ed422f553c28a"}:              tokenRatio,
		{Test: "generic-api-key/false positive 27", RuleID: "generic-api-key", OnlyIn: "ours", ValueSHA256: "7a7efadbfc90c93ad7e6b428ae68bddb216a86ca55fe313340045445ec3110ae"}:                     tokenRatio,
		{Test: "ibm-cloud-user-api-key/macro argument", RuleID: "ibm-cloud-user-api-key", OnlyIn: "ours", ValueSHA256: "c7649c445e79023e9b5d1588850de0e8911830fa5c7221cf2f6743a7d886a80c"}:          tokenRatio,
		{Test: "mongodb-atlas-service-account-secret/false positive 3", RuleID: "generic-api-key", OnlyIn: "ours", ValueSHA256: "7c43ea370a37424b1b50f2d925b775600bc2ab1d09504f8062421eff0d26271e"}: tokenRatio,
		{Test: "openweather-api-key/false positive 1", RuleID: "generic-api-key", OnlyIn: "ours", ValueSHA256: "840881e18cbe400765483cf840dfbbd39aa6304e39fb84a70b8e79ead298cc15"}:                  tokenRatio,
		{Test: "persona-production-api-key/false positive 1", RuleID: "generic-api-key", OnlyIn: "ours", ValueSHA256: "69c155098711bfadd5662f20bf15cafb12bf4b4f130b4e4bf22cd91c9057124e"}:           tokenRatio,
		{Test: "sendinblue-api-token/false positive 2", RuleID: "generic-api-key", OnlyIn: "ours", ValueSHA256: "1fb24a3ea1756022919a5c23fce9cc046ae44cbdc83658e65d3faef9a34971ec"}:                 tokenRatio,
		{Test: "sslmate-api-key.1/false positive 1", RuleID: "generic-api-key", OnlyIn: "ours", ValueSHA256: "0fe8da3097913b04d253a1f18af23ddd96fc0e60973a1cb010c3494e58c8437e"}:                    tokenRatio,
		{Test: "supabase-management-token/false positive 2", RuleID: "generic-api-key", OnlyIn: "ours", ValueSHA256: "5e5ec7e7e7476289f1cf9f9e67a546d6bd1df9d0904ba43f5055ce3553275cf5"}:            tokenRatio,
		{Test: "weatherstack-api-key.1/false positive 1", RuleID: "generic-api-key", OnlyIn: "ours", ValueSHA256: "bc3737d2f139bea32fde0e80eb7bbc34e929151720a3b322b25748881492a8c5"}:               tokenRatio,
		{Test: "zoho-oauth-token.1/false positive 1", RuleID: "generic-api-key", OnlyIn: "ours", ValueSHA256: "3a9bdc9736889f45cfa11dfd582e5038b927ba7bdae99926edb2db540a23e6d4"}:                   tokenRatio,
	}
}()

func secretSHA256(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestBetterleaksMatchesTheExpectedFindings(t *testing.T) {
	testsPath := "betterleaks/tests.json"
	data, err := os.ReadFile(testsPath)
	if err != nil {
		t.Skipf("%s is missing; run `task fetch:betterleaks-rules`", testsPath)
	}
	var inputs betterleaksInputFile
	if err := json.Unmarshal(data, &inputs); err != nil {
		t.Fatalf("%s: %v", testsPath, err)
	}
	expData, err := os.ReadFile("betterleaks/expected.json")
	if err != nil {
		t.Fatalf("the committed expectations are missing: %v", err)
	}
	var expected betterleaksExpectedFile
	if err := json.Unmarshal(expData, &expected); err != nil {
		t.Fatalf("betterleaks/expected.json: %v", err)
	}
	if inputs.Version != expected.BetterleaksVersion {
		t.Fatalf("%s was extracted from betterleaks %s, but expected.json is for %s; regenerate it with scripts/gen-betterleaks-expectations.py",
			testsPath, inputs.Version, expected.BetterleaksVersion)
	}
	c := mustParse(t, "[extend]\nuseBetterleaks = true\n")
	var diffs []betterleaksDiff
	usedKnown := map[betterleaksDiff]bool{}
	for _, tc := range inputs.Tests {
		key := tc.RuleID + "/" + tc.Name
		var ours []betterleaksFound
		bad := false
		for _, m := range c.Scan("db.t.c", tc.Input) {
			if m.Start < 0 || m.Length < 0 || m.Start+m.Length > len(tc.Input) {
				t.Errorf("%s: finding %s has out-of-range span %d+%d in %d bytes", key, m.RuleID, m.Start, m.Length, len(tc.Input))
				bad = true
				continue
			}
			ours = append(ours, betterleaksFound{RuleID: m.RuleID, ValueSHA256: secretSHA256(tc.Input[m.Start : m.Start+m.Length])})
		}
		if bad {
			continue
		}
		want := expected.Cases[key]
		ourCounts := map[betterleaksFound]int{}
		for _, f := range ours {
			ourCounts[f]++
		}
		wantCounts := map[betterleaksFound]int{}
		for _, f := range want {
			wantCounts[f]++
		}
		for f, n := range ourCounts {
			for range n - wantCounts[f] {
				diffs = append(diffs, betterleaksDiff{Test: key, RuleID: f.RuleID, OnlyIn: "ours", ValueSHA256: f.ValueSHA256})
			}
		}
		for f, n := range wantCounts {
			for range n - ourCounts[f] {
				diffs = append(diffs, betterleaksDiff{Test: key, RuleID: f.RuleID, OnlyIn: "betterleaks", ValueSHA256: f.ValueSHA256})
			}
		}
	}
	sort.Slice(diffs, func(i, j int) bool {
		a, b := diffs[i], diffs[j]
		if a.Test != b.Test {
			return a.Test < b.Test
		}
		if a.RuleID != b.RuleID {
			return a.RuleID < b.RuleID
		}
		if a.OnlyIn != b.OnlyIn {
			return a.OnlyIn < b.OnlyIn
		}
		return a.ValueSHA256 < b.ValueSHA256
	})
	var unexpected []betterleaksDiff
	for _, d := range diffs {
		if _, ok := knownBetterleaksDiffs[d]; ok {
			usedKnown[d] = true
			continue
		}
		unexpected = append(unexpected, d)
	}
	for k := range knownBetterleaksDiffs {
		if !usedKnown[k] {
			t.Errorf("stale known difference (no longer occurs): %s %s only in %s: %s", k.Test, k.RuleID, k.OnlyIn, k.ValueSHA256)
		}
	}
	if len(unexpected) > 0 {
		var b strings.Builder
		for i, d := range unexpected {
			if i >= 40 {
				b.WriteString("...\n")
				break
			}
			b.WriteString(d.Test + " " + d.RuleID + " only in " + d.OnlyIn + ": " + d.ValueSHA256 + "\n")
		}
		t.Errorf("%d unexpected differences from betterleaks:\n%s", len(unexpected), b.String())
	}
}
