package main

import (
	"database/sql"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/HolyArrs/holyarrs/app/backend/internal/core/database"
	"github.com/HolyArrs/holyarrs/app/backend/internal/core/outbound"
	"github.com/HolyArrs/holyarrs/app/backend/internal/updates"
)

// newUpdateChecker is the update check: once a day from the release feed,
// through the network policy (public only unless the setting allows the
// local network; never cloud metadata addresses). HOLYARRS_RELEASE_FEED
// points it elsewhere (tests).
func newUpdateChecker(s *database.Store) *updates.Checker {
	uc := &updates.Checker{
		Store: s, Version: version, ReleaseRepository: updates.ForkRepository,
		ReleaseFeed: env("HOLYARRS_RELEASE_FEED", updates.ForkReleaseFeed),
		// This release publishes complete container images. The upstream
		// signed list only contains the upstream distribution.
		ListKeys: []updates.PublicKey{},
	}
	uc.ClientFor = func(allowLocal bool) *http.Client {
		allow := outbound.PublicOnly
		if allowLocal {
			allow = outbound.NotMetadata
		}
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.Proxy = nil
		t.DialContext = outbound.WatchFakeIP(outbound.PolicyDialer(allow).DialContext)
		return &http.Client{Transport: t, Timeout: 15 * time.Second}
	}
	return uc
}

// updateCheckCmd is the read-only dry run a new version passes before the
// switch: it opens this config folder's databases read-only and refuses data
// newer than it knows. No database yet passes.
func updateCheckCmd(args []string, errOut io.Writer) int {
	fs := flag.NewFlagSet(updates.CheckCommand, flag.ContinueOnError)
	fs.SetOutput(errOut)
	dir := fs.String("config", "/config", "config folder")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	mainV, eventsV := database.SchemaVersions()
	for _, x := range []struct {
		name string
		know int
	}{{database.MainFile, mainV}, {database.EventsFile, eventsV}} {
		p := filepath.Join(*dir, x.name)
		if _, err := os.Stat(p); err != nil {
			continue
		}
		db, err := sql.Open("sqlite", database.FileURI(p)+"?mode=ro")
		if err != nil {
			fmt.Fprintf(errOut, "%s: %v\n", x.name, err)
			return 1
		}
		have, err := database.SchemaVersion(db)
		db.Close()
		if err != nil {
			fmt.Fprintf(errOut, "%s: %v\n", x.name, err)
			return 1
		}
		if have > x.know {
			fmt.Fprintf(errOut, "%s holds data newer than this version knows (%d > %d)\n", x.name, have, x.know)
			return 3
		}
	}
	return 0
}
