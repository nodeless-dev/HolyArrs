package updates

import (
	"context"
	"net/http"
	"net/http/httptest"

	domain "github.com/HolyArrs/holyarrs/app/backend/internal/core/model"
	"testing"
)

// The "what is new" link is kept only on the project's own release pages.
func TestUpdateLinkPinnedToProjectReleases(t *testing.T) {
	for link, keep := range map[string]bool{
		"https://github.com/HolyArrs/HolyArrs/releases/tag/v1.2.0":          true,
		"https://github.com/HolyArrs/HolyArrs/releases/":                    true,
		"https://example.com/r/v1.2.0":                                      false,
		"http://github.com/HolyArrs/HolyArrs/releases/tag/v1":               false,
		"https://github.com.evil.example/HolyArrs/HolyArrs/releases/tag/v1": false,
		"https://github.com/HolyArrs/HolyArrs/releasesX/tag/v1":             false,
		"https://github.com/HolyArrs/HolyArrs/releases/../../evil":          false,
		"https://user@github.com/HolyArrs/HolyArrs/releases/tag/v1":         false,
		"https://github.com:444/HolyArrs/HolyArrs/releases/tag/v1":          false,
		"javascript:alert(1)": false,
	} {
		w := newWorld(t)
		f := newFeed(t)
		w.e.ReleaseFeed = f.srv.URL
		f.body = `{"tag_name": "v1.2.0", "html_url": "` + link + `"}`
		i := w.e.CheckUpdate(context.Background())
		if (i.Link != "") != keep || (keep && i.Link != link) {
			t.Errorf("%s: link %q", link, i.Link)
		}
	}
}

func TestNewerPreRelease(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"v1.0.0-rc1", "v1.0.0", false},
		{"v1.0.0", "v1.0.0-rc1", true},
		{"v1.0.1-rc1", "v1.0.0", true},
		{"v1.0.0-rc2", "v1.0.0-rc1", false},
		{"v1.1.0", "v1.0.0", true},
	} {
		if got := Newer(c.a, c.b); got != c.want {
			t.Errorf("Newer(%s, %s) = %v", c.a, c.b, got)
		}
	}
}

// A pre-release never gives a notice unless the owner opts in.
func TestPreReleaseNoticeOnlyWhenOptedIn(t *testing.T) {
	w := newWorld(t)
	f := newFeed(t)
	w.e.ReleaseFeed = f.srv.URL
	f.body = `{"tag_name": "v99.0.0-anything"}`
	if c := w.run(t)["update"]; c.State != OK {
		t.Fatalf("pre-release gave a notice: %+v", c)
	}
	if i := w.e.Update(context.Background()); i.Newer {
		t.Fatalf("newer: %+v", i)
	}
	on := true
	st, err := ReadSettings(context.Background(), w.s)
	if err != nil {
		t.Fatal(err)
	}
	st.UpdatePrerelease = &on
	if err := SaveSettings(context.Background(), w.s, st, domain.System); err != nil {
		t.Fatal(err)
	}
	if st2, _ := ReadSettings(context.Background(), w.s); st2.UpdatePrerelease == nil || !*st2.UpdatePrerelease {
		t.Fatalf("not saved: %+v", st2)
	}
	if i := w.e.Update(context.Background()); !i.Newer {
		t.Fatalf("opted in, no notice: %+v", i)
	}
}

// Redirects: at most 3, never to another scheme.
func TestUpdateRedirects(t *testing.T) {
	hops := 0
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/loop":
			hops++
			http.Redirect(w, r, srv.URL+"/loop", http.StatusFound)
		case "/two":
			http.Redirect(w, r, srv.URL+"/one", http.StatusFound)
		case "/one":
			http.Redirect(w, r, srv.URL+"/feed", http.StatusFound)
		case "/scheme":
			http.Redirect(w, r, "https://"+r.Host+"/feed", http.StatusFound)
		default:
			_, _ = w.Write([]byte("v1.5.0"))
		}
	}))
	defer srv.Close()
	w := newWorld(t)
	w.e.ReleaseFeed = srv.URL + "/two"
	if i := w.e.CheckUpdate(context.Background()); i.Latest != "v1.5.0" {
		t.Fatalf("two hops: %+v", i)
	}
	w.e.ReleaseFeed = srv.URL + "/loop"
	if i := w.e.CheckUpdate(context.Background()); i.Problem == "" || hops > 4 {
		t.Fatalf("loop: %d %+v", hops, i)
	}
	w.e.ReleaseFeed = srv.URL + "/scheme"
	if i := w.e.CheckUpdate(context.Background()); i.Problem == "" {
		t.Fatalf("scheme change followed: %+v", i)
	}
}

func TestForkReleaseFeedDiscardsOfficialNotice(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	f := newFeed(t)
	w.e.ReleaseRepository = ForkRepository
	w.e.ReleaseFeed = f.srv.URL
	w.e.ListKeys = []PublicKey{}
	w.e.Version = "2.0.0"
	if err := w.e.saveSetting(ctx, settingUpdateURL, DefaultReleaseFeed); err != nil {
		t.Fatal(err)
	}
	if err := w.e.saveSetting(ctx, settingUpdateState, `{"feed":"https://api.github.com/repos/HolyArrs/HolyArrs/releases/latest","latest":"v9.0.0","checked_at":"2026-01-01T00:00:00Z"}`); err != nil {
		t.Fatal(err)
	}
	if info := w.e.Update(ctx); info.Newer || info.Latest != "" || info.CheckedAt != nil || info.Feed != f.srv.URL {
		t.Fatalf("cached official notice: %+v", info)
	}
	if w.e.listMode() || w.e.CanInstall() {
		t.Fatal("official in-app updates unexpectedly enabled")
	}
	f.body = `{"tag_name":"v2.1.0","html_url":"https://github.com/nodeless-dev/HolyArrs/releases/tag/v2.1.0"}`
	if info := w.e.CheckUpdate(ctx); !info.Newer || info.Link != "https://github.com/nodeless-dev/HolyArrs/releases/tag/v2.1.0" {
		t.Fatalf("fork notice: %+v", info)
	}
	if stored := w.e.setting(ctx, settingUpdateURL); stored != DefaultReleaseFeed {
		t.Fatalf("original settings changed: %q", stored)
	}
	f.body = `{"tag_name":"v2.2.0","html_url":"https://github.com/HolyArrs/HolyArrs/releases/tag/v2.2.0"}`
	if info := w.e.CheckUpdate(ctx); info.Link != "" {
		t.Fatalf("official link accepted: %+v", info)
	}
}

func TestForkReleaseFeedSelectsReleaseChannel(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	f := newFeed(t)
	w.e.ReleaseRepository = ForkRepository
	w.e.ReleaseFeed = f.srv.URL
	w.e.ListKeys = []PublicKey{}
	w.e.Version = "2.0.0"
	f.body = `[
		{"tag_name":"v9.0.0","draft":true},
		{"tag_name":"v2.1.0"},
		{"tag_name":"v2.3.0-rc.1","prerelease":true},
		{"tag_name":"v2.2.0","html_url":"https://github.com/nodeless-dev/HolyArrs/releases/tag/v2.2.0"}
	]`
	if err := w.e.saveSetting(ctx, settingUpdateURL, DefaultURL); err != nil {
		t.Fatal(err)
	}
	if info := w.e.CheckUpdate(ctx); info.Latest != "v2.2.0" || !info.Newer || info.Link == "" {
		t.Fatalf("stable channel: %+v", info)
	}
	if err := w.e.saveSetting(ctx, settingUpdatePre, "true"); err != nil {
		t.Fatal(err)
	}
	if info := w.e.CheckUpdate(ctx); info.Latest != "v2.3.0-rc.1" || !info.Newer {
		t.Fatalf("prerelease channel: %+v", info)
	}
}
