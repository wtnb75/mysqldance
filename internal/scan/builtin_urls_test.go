package scan

import (
	"reflect"
	"testing"
)

func urlsConfig(t *testing.T, extra string) *Config {
	t.Helper()
	return mustParse(t, "[extend]\nuseBuiltin = [\"urls\"]\n"+extra)
}

func TestURLRuleFindsTheHostOfRealURLs(t *testing.T) {
	c := urlsConfig(t, "")
	for value, want := range map[string][]string{
		"https://hooks.slack.com/services/T0/B0/xyz":      {"hooks.slack.com"},
		"http://api.stripe.com":                           {"api.stripe.com"},
		"HTTPS://API.Stripe.com:8443/v1?x=1":              {"API.Stripe.com"},
		"s3://prod-bucket/key":                            {"prod-bucket"},
		"gs://prod-bucket/key":                            {"prod-bucket"},
		"ftp://files.corp.net/a":                          {"files.corp.net"},
		"wss://stream.example.io/ws":                      {"stream.example.io"},
		"ws://203.0.113.5:9000/":                          {"203.0.113.5"},
		"https://user:pw@pay.vendor.com/x":                {"pay.vendor.com"},
		"https://[2001:db8::1]:443/":                      {"[2001:db8::1]"},
		"a https://one.com/ and http://two.org/ b":        {"one.com", "two.org"},
		"https://example.com.evil.net/":                   {"example.com.evil.net"},
		"https://notexample.com/":                         {"notexample.com"},
		"https://evil.net/?next=https://example.com/":     {"evil.net"},
		"https://localhost.evil.net/":                     {"localhost.evil.net"},
		"https://127.0.0.1.evil.net/":                     {"127.0.0.1.evil.net"},
		"https://test.com/":                               {"test.com"},
		"https://local.net/":                              {"local.net"},
		"https://x.invalid.com/":                          {"x.invalid.com"},
		"https://user@example.com@evil.net/":              {"evil.net"},
		"see https://good.example.com/a, https://bad.io/": {"bad.io"},
	} {
		got := secrets(c, "url-non-test-host", value)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%q: found %v, want %v", value, got, want)
		}
	}
}

func TestURLRuleSkipsReservedAndLoopbackHosts(t *testing.T) {
	c := urlsConfig(t, "")
	for _, value := range []string{
		"http://localhost/",
		"http://localhost:8080/x",
		"http://LOCALHOST/",
		"https://127.0.0.1/",
		"https://127.1.2.3:80/",
		"http://[::1]:3000/",
		"https://app.localhost/",
		"https://shop.test/",
		"https://a.b.test/",
		"https://foo.example/",
		"https://foo.invalid/",
		"https://printer.local/",
		"https://example.com/",
		"https://www.example.com/",
		"https://example.net",
		"https://api.example.org/v1",
		"s3://x.example/key",
		"https://user:pw@example.com/",
		"https://example.com./",
		"no url here",
		"mailto:a@b.com",
		"//cdn.real.com/x.js",
	} {
		if got := secrets(c, "url-non-test-host", value); len(got) != 0 {
			t.Errorf("%q: found %v, want nothing", value, got)
		}
	}
}

func TestURLRuleIsOffUnlessAsked(t *testing.T) {
	c := mustParse(t, "[extend]\nuseBuiltin = [\"pii\"]\n")
	if got := secrets(c, "url-non-test-host", "https://hooks.slack.com/x"); len(got) != 0 {
		t.Errorf("urls rule is on without useBuiltin: %v", got)
	}
	d := mustParse(t, "[extend]\nuseBuiltin = [\"pii\", \"urls\"]\n")
	if got := secrets(d, "url-non-test-host", "https://hooks.slack.com/x"); len(got) != 1 {
		t.Errorf("urls rule missing next to pii: %v", got)
	}
}

func TestURLRuleUserAllowlist(t *testing.T) {
	// The default target is the host alone.
	c := urlsConfig(t, "[allowlist]\nregexes = ['''^sandbox\\.vendor\\.com$''']\n")
	if got := secrets(c, "url-non-test-host", "https://sandbox.vendor.com/x https://api.vendor.com/y"); !reflect.DeepEqual(got, []string{"api.vendor.com"}) {
		t.Errorf("secret target: found %v", got)
	}
	// regexTarget = "match" sees the scheme and the host.
	d := urlsConfig(t, "[allowlist]\nregexTarget = \"match\"\nregexes = ['''^https://hooks\\.test\\.internal$''']\n")
	got := secrets(d, "url-non-test-host", "https://hooks.test.internal/a http://hooks.test.internal/b https://hooks.prod.internal/c")
	if want := []string{"hooks.test.internal", "hooks.prod.internal"}; !reflect.DeepEqual(got, want) {
		t.Errorf("match target: found %v, want %v", got, want)
	}
	// A rule-level allowlist of the user's own copy of the rule works too.
	own := mustParse(t, `
[[rules]]
id = "url-non-test-host"
regex = '''(?i)\bhttps?://([a-z0-9.\-]+)'''
secretGroup = 1
[[rules.allowlists]]
regexTarget = "match"
regexes = ['''://staging\.''']
`)
	if got := secrets(own, "url-non-test-host", "http://staging.a.com http://b.com"); !reflect.DeepEqual(got, []string{"b.com"}) {
		t.Errorf("rule allowlist: found %v", got)
	}
}

func TestURLRuleDoesNotSwallowALaterHost(t *testing.T) {
	c := urlsConfig(t, "")
	for value, want := range map[string][]string{
		`https://evil.net","o":"x@corp.com`:      {"evil.net"},
		`https://evil.net;a@example.com`:         {"evil.net"},
		`<a href="https://evil.net">m@x.com`:     {"evil.net"},
		`{"u":"https://evil.net","m":"a@b.com"}`: {"evil.net"},
		`https://evil.net, mail me@example.com`:  {"evil.net"},
		`https://user:pw@pay.vendor.com/x`:       {"pay.vendor.com"},
		`https://user@example.com@evil.net/`:     {"evil.net"},
	} {
		got := secrets(c, "url-non-test-host", value)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%q: found %v, want %v", value, got, want)
		}
	}
}

func TestURLRuleIsNotInThePIIOrDefaultSets(t *testing.T) {
	for _, names := range [][]string{{"pii"}, {"pii", "pii-columns"}} {
		c, err := WithBuiltin(names...)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range ruleIDs(c) {
			if id == "url-non-test-host" {
				t.Errorf("useBuiltin %v includes the urls rule", names)
			}
		}
	}
}

func TestBuiltinNamesIncludeURLs(t *testing.T) {
	if got, want := BuiltinNames(), []string{"pii", "pii-columns", "urls"}; !reflect.DeepEqual(got, want) {
		t.Errorf("BuiltinNames = %v, want %v", got, want)
	}
}
