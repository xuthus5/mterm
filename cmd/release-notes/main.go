// Command release-notes builds mterm's release manifest, checksums and
// structured GitHub Release notes.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"mterm/internal/releasenotes"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "manifest":
		err = runManifest(os.Args[2:])
	case "render":
		err = runRender(os.Args[2:])
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "release-notes:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: release-notes manifest --assets DIR --out-dir DIR --repository OWNER/REPO --tag TAG [options]")
	fmt.Fprintln(os.Stderr, "       release-notes render --assets DIR --repository OWNER/REPO --tag TAG --channel stable|nightly --out FILE [options]")
}

func runManifest(args []string) error {
	flags := flag.NewFlagSet("manifest", flag.ContinueOnError)
	assetsDir := flags.String("assets", "", "directory containing release assets")
	outDir := flags.String("out-dir", "", "directory for mterm-manifest.json and aggregate checksums")
	repository := flags.String("repository", os.Getenv("GITHUB_REPOSITORY"), "GitHub repository")
	version := flags.String("version", "", "release version; defaults to the tag without its leading v")
	tag := flags.String("tag", "", "GitHub release tag")
	commit := flags.String("commit", os.Getenv("GITHUB_SHA"), "source commit")
	channel := flags.String("channel", "stable", "stable or nightly")
	published := flags.String("published-at", "", "release timestamp")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *assetsDir == "" || *outDir == "" || *repository == "" || *tag == "" {
		return fmt.Errorf("--assets, --out-dir, --repository and --tag are required")
	}
	*version = effectiveVersion(*version, *tag)
	if *version == "" {
		return fmt.Errorf("release version is empty")
	}
	if *published == "" {
		*published = time.Now().UTC().Format(time.RFC3339)
	}
	assets, err := releasenotes.Catalog(*assetsDir, *repository, *tag)
	if err != nil {
		return err
	}
	if err := releasenotes.ValidateCatalog(assets); err != nil {
		return err
	}
	if err := releasenotes.ValidateRequired(assets, strings.ToLower(*channel)); err != nil {
		return err
	}
	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	manifestPath := filepath.Join(*outDir, releasenotes.ManifestFileName)
	if err := releasenotes.WriteManifest(manifestPath, assets, releasenotes.ManifestOptions{
		Version: *version, ReleaseTag: *tag, Repository: *repository,
		Channel: strings.ToLower(*channel), Commit: *commit, PublishedAt: *published,
	}); err != nil {
		return err
	}
	checksumPath := filepath.Join(*outDir, releasenotes.AggregateChecksumName(*version))
	if err := releasenotes.WriteChecksums(checksumPath, *assetsDir, assets, manifestPath); err != nil {
		return err
	}
	fmt.Printf("release-notes: wrote %s\nrelease-notes: wrote %s\n", manifestPath, checksumPath)
	return nil
}

func runRender(args []string) error {
	flags := flag.NewFlagSet("render", flag.ContinueOnError)
	assetsDir := flags.String("assets", "", "directory containing release assets")
	repository := flags.String("repository", os.Getenv("GITHUB_REPOSITORY"), "GitHub repository")
	version := flags.String("version", "", "release version; defaults to the tag")
	tag := flags.String("tag", "", "GitHub release tag")
	commit := flags.String("commit", os.Getenv("GITHUB_SHA"), "source commit")
	channel := flags.String("channel", "stable", "stable or nightly")
	published := flags.String("published-at", "", "release timestamp")
	changelogFile := flags.String("changelog-file", "", "optional Markdown changelog from GitHub release notes")
	out := flags.String("out", "-", "output Markdown path, or - for stdout")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *assetsDir == "" || *repository == "" || *tag == "" {
		return fmt.Errorf("--assets, --repository and --tag are required")
	}
	*version = effectiveVersion(*version, *tag)
	if *version == "" {
		return fmt.Errorf("release version is empty")
	}
	changelog := ""
	if *changelogFile != "" {
		data, err := os.ReadFile(*changelogFile)
		if err != nil {
			return fmt.Errorf("read changelog: %w", err)
		}
		changelog = string(data)
	}
	assets, err := releasenotes.Catalog(*assetsDir, *repository, *tag)
	if err != nil {
		return err
	}
	note, err := releasenotes.Render(assets, releasenotes.RenderOptions{
		Version: *version, Tag: *tag, Repository: *repository, Channel: strings.ToLower(*channel),
		Commit: *commit, Published: *published, Changelog: changelog,
	})
	if err != nil {
		return err
	}
	if *out == "-" {
		fmt.Print(note)
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	if err := os.WriteFile(*out, []byte(note), 0o644); err != nil {
		return fmt.Errorf("write release notes: %w", err)
	}
	fmt.Printf("release-notes: wrote %s\n", *out)
	return nil
}

func effectiveVersion(version, tag string) string {
	version = strings.TrimSpace(strings.TrimPrefix(version, "v"))
	if version != "" {
		return version
	}
	return strings.TrimSpace(strings.TrimPrefix(tag, "v"))
}
