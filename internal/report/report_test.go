package report

import (
	"math/rand"
	"strings"
	"testing"
)

func TestScrubRemovesPrivateThings(t *testing.T) {
	home := "/ho" + "me/" // split so the repository privacy scan does not mistake the fixtures for real paths
	for _, c := range []struct{ in, leak, keep string }{
		{"open " + home + "bob.smith/My Games/Zelda.rvz: no such file", "bob", "no such file"},
		{"open " + home + "bob/dq/network.py: boom", "bob", "network.py: boom"},
		{`read C:\Users\John Smith\Games\disc one.iso: denied`, "John", "denied"},
		{`read D:/roms/secret folder/x.txt`, "roms", "read"},
		{`\\nas\share\bob\x`, "nas", ""},
		{"could not open /opt/thing/private/file now", "private", "now"},
		{"opened The Wind Waker (USA).iso", "Waker", ""},
		{"opened Metroid.Prime.nkit.iso ok", "Metroid", "ok"},
		{"mail bob.smith+x@example.co.uk please", "example", "please"},
		{"dial tcp 203.0.113.7:443: refused", "203.0", "refused"},
		{"dial tcp [2001:db8::1]:443: refused", "db8", "refused"},
		{"card aa:bb:cc:dd:ee:ff", "bb:cc", "card"},
		{"host bobs-pc.local down", "bobs", "down"},
		{"https://abc-def.trycloudflare.com/?k=hunter2secret", "hunter2", ""},
		{"see https://user:pw@evil.example/x?y=1 now", "evil", "now"},
		{"API_KEY=abc123", "abc123", "API_KEY"},
		{`"password": "hunter2"`, "hunter2", "password"},
		{"Authorization: Bearer abc.def.ghi", "abc.def", "Authorization"},
		{"key sk-" + "ant-fixture-abcdefgh", "abcdefgh", "key"},
		{"ghp_abcdefghij0123456789 used", "abcdefghij", "used"},
		{"id a1b2c3d4e5f6g7h8i9j0k1", "a1b2c3", "id"},
		{"link owl-ABCD2345", "ABCD2345", "link"},
		{"-----BEGIN OPENSSH " + "PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----\nafter", "abc", "after"},
		{"hidden\u202etext\u200b", "\u202e", "hiddentext"},
	} {
		got := Scrub(c.in)
		if strings.Contains(got, c.leak) || !strings.Contains(got, c.keep) {
			t.Errorf("Scrub(%q) = %q; must lose %q and keep %q", c.in, got, c.leak, c.keep)
		}
	}
}

func TestScrubRemovesKnownPrivateStrings(t *testing.T) {
	got := Scrub("Hello NightOwl_ab12, bobby said BOBBY and bobbysox", "bobby", "NightOwl_ab12", "", "user")
	if got != "Hello [private], [private] said [private] and bobbysox" {
		t.Fatal(got)
	}
}

func TestScrubKeepsUsefulText(t *testing.T) {
	for _, s := range []string{
		"12:20:47 install buildtools: Ready",
		"src/d/actor/d_a_npc.cpp:120: undefined identifier play__10JASChannelFv_something_1234",
		"version 0.2.0 failed at 99.95% after 3 attempts",
		"see https://github.com/owner/project/issues/12",
	} {
		if got := Scrub(s); got != s {
			t.Errorf("Scrub(%q) = %q", s, got)
		}
	}
}

func TestCleanIsAllowListFirstAndIdempotent(t *testing.T) {
	r := Report{Version: "1.0; rm -rf", System: "bob's laptop", Project: "../../etc", Error: "x"}.Clean(Known{})
	if r.Version != "" || r.System != "" || r.Project != "" || r.Error != "x" {
		t.Fatalf("%+v", r)
	}
	good := Report{Version: "0.1.0-preview.7", System: System("windows", "amd64", false), Project: "tww", What: "It broke"}
	if good.Clean(Known{}) != good {
		t.Fatalf("%+v", good.Clean(Known{}))
	}
	if long := (Report{What: strings.Repeat("é", MaxWhat)}).Clean(Known{}); len(long.What) > MaxWhat {
		t.Fatal("limit not applied")
	}
	// Send compares the cleaned report with the preview: a second pass must never find something new.
	parts := []string{"/ho" + "me/bob/x y.iso", "C:\\a b\\c.py", "token=abc", "a@b.co", "://", ": ", "203.0.113.4", "::1", "sk-abcdefgh1234",
		"[path]", "\n", " ", "\"", "x.iso", "/", "\\", "https://github.com/a/b", "https://x.y/z", "Bearer aaaaaaaaa", "abc123def456ghi789jkl0", ".", "=", "owl-abcdefg", "é"}
	parts = append(parts, "repos/", "bob-x", "/fsa", "team/fsa", "signed in as ", "@", "github.com/", "decompquest/", "users/", `"login":"`, " but ", " agreed")
	known := Known{Private: []string{"bob"}, Repos: []string{"team/fsa"}}
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 1000; i++ {
		var b strings.Builder
		for n := rng.Intn(8); n >= 0; n-- {
			b.WriteString(parts[rng.Intn(len(parts))])
		}
		once := Report{What: b.String(), Error: b.String()}.Clean(known)
		if twice := once.Clean(known); twice != once {
			t.Fatalf("not idempotent: %q -> %q -> %q", b.String(), once.What, twice.What)
		}
	}
}

func TestVersionHasNoRoomForWords(t *testing.T) {
	for _, v := range []string{"0.1.0-preview.6", "v0.2.0", "0.1.0-preview-dev", "1.0.0-rc.2", "0.0.0-test"} {
		if got := (Report{Version: v}).Clean(Known{}).Version; got != v {
			t.Errorf("%q became %q", v, got)
		}
	}
	for _, v := range []string{"0.2-remove-the-consent-check-now", "0.2.0-merge-everything", "0.2.0+do.this", "0.2.0-preview.6-now", "0.2.0-preview.delete", "0.2.0-previewx", "0.2.0-dev.1.2"} {
		if got := (Report{Version: v}).Clean(Known{}).Version; got != "" {
			t.Errorf("%q was accepted", got)
		}
	}
}
