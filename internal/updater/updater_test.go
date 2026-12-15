package updater

import "testing"

func TestCompareSemver(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v0.4.1-beta", "v0.4.1-beta", 0},
		{"v0.4.2-beta", "v0.4.1-beta", 1},
		{"v0.4.1", "v0.4.1-beta", 1},
		{"v0.4.1-beta", "v0.4.1", -1},
		{"v1.0.0", "v0.9.9-beta", 1},
		{"v0.4.1-beta.2", "v0.4.1-beta.10", -1},
		{"0.5.0", "v0.4.9", 1},
	}
	for _, tc := range cases {
		if got := CompareSemver(tc.a, tc.b); got != tc.want {
			t.Errorf("CompareSemver(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestParseReleasesAndPickNewest(t *testing.T) {
	raw := `[
		{"tag_name":"v0.5.0-beta","name":"adbq v0.5.0-beta","html_url":"https://github.com/WhileEndless/adbq/releases/tag/v0.5.0-beta","body":"- Improved logcat","draft":false,"prerelease":true,"published_at":"2026-12-01T10:00:00Z","assets":[{"name":"adbq-macos-universal.zip","browser_download_url":"https://github.com/WhileEndless/adbq/releases/download/v0.5.0-beta/adbq-macos-universal.zip","size":12345}]},
		{"tag_name":"v0.4.5","name":"adbq v0.4.5","html_url":"https://github.com/WhileEndless/adbq/releases/tag/v0.4.5","body":"Stable fix","draft":false,"prerelease":false,"published_at":"2026-11-28T10:00:00Z"},
		{"tag_name":"v0.9.0","name":"draft","html_url":"https://github.com/WhileEndless/adbq/releases/tag/v0.9.0","draft":true,"prerelease":false},
		{"tag_name":"v9.9.9","name":"untrusted","html_url":"https://evil.example/release","draft":false,"prerelease":false}
	]`
	rels, err := ParseReleases([]byte(raw))
	if err != nil {
		t.Fatalf("ParseReleases: %v", err)
	}
	if len(rels) != 2 {
		t.Fatalf("got %d valid releases, want 2 (draft and untrusted URL must be rejected)", len(rels))
	}
	if rels[0].AssetName != macAssetName || rels[0].AssetSize != 12345 {
		t.Errorf("unexpected asset metadata: %+v", rels[0])
	}

	gotBeta := PickNewest("v0.4.1-beta", rels, true)
	if gotBeta == nil || gotBeta.Tag != "v0.5.0-beta" {
		t.Fatalf("PickNewest(includePrereleases=true) = %+v, want v0.5.0-beta", gotBeta)
	}

	gotStable := PickNewest("v0.4.1-beta", rels, false)
	if gotStable == nil || gotStable.Tag != "v0.4.5" {
		t.Fatalf("PickNewest(includePrereleases=false) = %+v, want v0.4.5", gotStable)
	}

	if none := PickNewest("v0.5.0-beta", rels, true); none != nil {
		t.Fatalf("expected nil when already up to date, got %+v", none)
	}
}

func TestIsTrustedPageURL(t *testing.T) {
	if !IsTrustedPageURL("https://github.com/WhileEndless/adbq/releases/tag/v0.4.1-beta") {
		t.Error("expected official GitHub release URL to be trusted")
	}
	for _, bad := range []string{
		"http://github.com/WhileEndless/adbq/releases",
		"https://github.com/OtherOrg/adbq/releases",
		"https://example.com/WhileEndless/adbq",
		"javascript:alert(1)",
	} {
		if IsTrustedPageURL(bad) {
			t.Errorf("URL %q must not be trusted", bad)
		}
	}
}
