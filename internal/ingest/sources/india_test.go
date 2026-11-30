package sources

import "testing"

func TestIsIndiaProvider(t *testing.T) {
	for _, name := range []string{
		"naukri", "hirist", "iimjobs", "shine", "instahyre", "keka", "darwinbox",
		"foundit", "cutshort", "unstop", "herkey",
		"zohorecruit", "freshteam", "greythr", "pyjamahr",
		"greenhouse", "lever", "workday", "ashby",
	} {
		if !IsIndiaProvider(name) {
			t.Errorf("IsIndiaProvider(%q) = false, want true", name)
		}
	}
	for _, name := range []string{
		"linkedin", "indeed", "adzuna", "monster", "glassdoor", "wellfound", "",
	} {
		if IsIndiaProvider(name) {
			t.Errorf("IsIndiaProvider(%q) = true, want false", name)
		}
	}
}

func TestIndiaOnlyEnabledFrom(t *testing.T) {
	getenv := func(v string) func(string) string {
		return func(string) string { return v }
	}
	for _, v := range []string{"1", "true", "TRUE", " True "} {
		if !IndiaOnlyEnabledFrom(getenv(v)) {
			t.Errorf("IndiaOnlyEnabledFrom(%q) = false, want true", v)
		}
	}
	for _, v := range []string{"", "0", "false", "yes"} {
		if IndiaOnlyEnabledFrom(getenv(v)) {
			t.Errorf("IndiaOnlyEnabledFrom(%q) = true, want false", v)
		}
	}
}

func TestIndiaProviderNamesCoversAllowlist(t *testing.T) {
	names := IndiaProviderNames()
	if len(names) != len(IndiaProviders) {
		t.Fatalf("IndiaProviderNames() returned %d names, allowlist has %d", len(names), len(IndiaProviders))
	}
	for _, name := range names {
		if !IndiaProviders[name] {
			t.Errorf("IndiaProviderNames() returned %q, not in allowlist", name)
		}
	}
}
