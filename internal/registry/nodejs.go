package registry

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/datamitsu/datamitsu/internal/httpx"
	"golang.org/x/mod/semver"
)

const nodejsFallbackLTSVersion = "24.14.0"

type nodejsRelease struct {
	Cycle  string `json:"cycle"`
	Latest string `json:"latest"`
	LTS    any    `json:"lts"`
	EOL    any    `json:"eol"`
}

var nodejsHTTPClient = &http.Client{Transport: nil, CheckRedirect: nil, Jar: nil, Timeout: 15 * time.Second}

// GetLatestNodeLTSVersion returns the latest non-EOL Node.js LTS version from
// endoflife.date, falling back to a pinned version on failure.
func GetLatestNodeLTSVersion(ctx context.Context) (string, error) {
	return getLatestNodeLTSVersionFromURL(ctx, "https://endoflife.date/api/nodejs.json")
}

func getLatestNodeLTSVersionFromURL(ctx context.Context, url string) (string, error) {
	if err := httpx.GuardOffline("Node.js release lookup"); err != nil {
		return nodejsFallbackLTSVersion, err
	}
	var releases []nodejsRelease
	if err := getJSON(ctx, nodejsHTTPClient, "endoflife.date", url, 10<<20, &releases); err != nil {
		return nodejsFallbackLTSVersion, fmt.Errorf("failed to fetch Node.js releases: %w", err)
	}

	version := filterLatestLTS(releases)
	if version == "" {
		return nodejsFallbackLTSVersion, errors.New("no LTS version found in Node.js releases")
	}

	return version, nil
}

func filterLatestLTS(releases []nodejsRelease) string {
	for _, r := range releases {
		if !isLTS(r) {
			continue
		}
		if parseEOLField(r.EOL) {
			continue
		}
		if r.Latest != "" {
			return r.Latest
		}
	}
	return ""
}

func isLTS(r nodejsRelease) bool {
	switch v := r.LTS.(type) {
	case bool:
		return v
	case string:
		return v != "" && v != "false"
	default:
		return false
	}
}

type nodeDistRelease struct {
	Version string `json:"version"`
	Date    string `json:"date"`
	LTS     any    `json:"lts"`
}

// NodeLTSRelease selects a stable release in the chosen LTS line, at or below latest.
func NodeLTSRelease(ctx context.Context, client *http.Client, distBaseURL, latest string, minAge int) (string, error) {
	version := "v" + latest
	if !semver.IsValid(version) || semver.Canonical(version) != version {
		return "", fmt.Errorf("invalid Node.js LTS version %q", latest)
	}
	if minAge < 0 {
		return "", errors.New("minimum release age for Node.js cannot be negative")
	}

	if minAge == 0 {
		return latest, nil
	}
	var releases []nodeDistRelease
	if err := getJSON(ctx, client, "nodejs.org", distBaseURL+"/index.json", 10<<20, &releases); err != nil {
		return "", fmt.Errorf("fetch Node.js distribution index: %w", err)
	}
	selected, err := selectNodeLTSRelease(releases, version, time.Now().Add(-time.Duration(minAge)*time.Minute))
	if errors.Is(err, errNodeReleaseTooYoung) {
		return "", fmt.Errorf("%w in the %s LTS line (minimum age: %d minutes); use --min-age 0 to disable the age filter", err, semver.Major(version), minAge)
	}
	return selected, err
}

var errNodeReleaseTooYoung = errors.New("no Node.js release old enough")

func selectNodeLTSRelease(releases []nodeDistRelease, latest string, cutoff time.Time) (string, error) {
	var best string
	var tooYoung bool
	for _, r := range releases {
		if codename, ok := r.LTS.(string); !ok || codename == "" {
			continue
		}
		v := r.Version
		if !semver.IsValid(v) || semver.Prerelease(v) != "" || semver.Major(v) != semver.Major(latest) || semver.Compare(v, latest) > 0 {
			continue
		}
		day, err := time.Parse(time.DateOnly, r.Date)
		// The index gives no publication time. Admit only after the whole UTC day ages out.
		if err != nil {
			return "", fmt.Errorf("invalid release date for Node.js %s: %w", v, err)
		}
		if day.AddDate(0, 0, 1).After(cutoff) {
			tooYoung = true
			continue
		}
		if semver.Compare(v, best) > 0 {
			best = v
		}
	}
	if best == "" {
		if tooYoung {
			return "", errNodeReleaseTooYoung
		}
		return "", fmt.Errorf("no matching release in the Node.js distribution index for the %s LTS line", semver.Major(latest))
	}
	return strings.TrimPrefix(best, "v"), nil
}
