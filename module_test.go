package jellyfinmovie

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	destinationrules "github.com/gzg1984/destination-rule-protocol"
)

func inspectBaseline(t *testing.T, root string) Baseline {
	t.Helper()
	raw, err := (Module{}).InspectDirectory(root)
	if err != nil {
		t.Fatalf("inspect directory: %v", err)
	}
	var baseline Baseline
	if err := json.Unmarshal(raw, &baseline); err != nil {
		t.Fatalf("decode baseline: %v", err)
	}
	return baseline
}

func TestInspectReportsMismatchedMovieFilename(t *testing.T) {
	root := t.TempDir()
	movieDir := filepath.Join(root, "Arrival (2016)")
	if err := os.Mkdir(movieDir, 0755); err != nil {
		t.Fatalf("create movie directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(movieDir, "Different Name.mkv"), []byte("video"), 0600); err != nil {
		t.Fatalf("create movie file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "loose.mp4"), []byte("video"), 0600); err != nil {
		t.Fatalf("create root video: %v", err)
	}

	baseline := inspectBaseline(t, root)
	if baseline.VideoCount != 2 || baseline.RootVideoCount != 1 ||
		baseline.CandidateMovieCount != 0 || len(baseline.MovieFolders) != 1 {
		t.Fatalf("unexpected scan counts: %#v", baseline)
	}
	if baseline.MovieFolders[0].Status != "review" || len(baseline.MovieFolders[0].Issues) != 2 {
		t.Fatalf("expected filename and missing NFO issues: %#v", baseline.MovieFolders[0])
	}
}

func TestInspectExcludesEpisodeLayout(t *testing.T) {
	root := t.TempDir()
	seasonDir := filepath.Join(root, "Season 01")
	if err := os.Mkdir(seasonDir, 0755); err != nil {
		t.Fatalf("create season directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(seasonDir, "Example Series S01E01.mkv"), []byte("video"), 0600); err != nil {
		t.Fatalf("create episode file: %v", err)
	}

	baseline := inspectBaseline(t, root)
	if baseline.CandidateMovieCount != 0 || len(baseline.MovieFolders) != 1 {
		t.Fatalf("episode directory must not be a movie candidate: %#v", baseline)
	}
	if baseline.MovieFolders[0].Status != "unsupported" ||
		!strings.Contains(strings.Join(baseline.MovieFolders[0].Issues, " "), "连续剧集") {
		t.Fatalf("episode directory should be marked unsupported: %#v", baseline.MovieFolders[0])
	}
}

func TestBuildPlanReturnsProposalsWithoutChangingFiles(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"Loose.mkv", "Example Series S01E01.mkv"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("video"), 0600); err != nil {
			t.Fatalf("create video: %v", err)
		}
	}
	baseline := inspectBaseline(t, root)
	rawBaseline, err := json.Marshal(baseline)
	if err != nil {
		t.Fatalf("encode baseline: %v", err)
	}

	plan, err := (Module{}).BuildPlan(destinationrules.PlanInput{Root: root, Baseline: rawBaseline})
	if err != nil {
		t.Fatalf("build plan: %v", err)
	}
	var hasMove, hasUnsupported bool
	for _, item := range plan.Items {
		hasMove = hasMove || len(item.Actions) == 1 && item.Actions[0].Type == destinationrules.ActionTypeMove
		hasUnsupported = hasUnsupported || item.Status == destinationrules.PlanItemStatusUnsupported
	}
	if len(plan.Items) != 2 || !hasMove || !hasUnsupported {
		t.Fatalf("unexpected proposed plan: %#v", plan)
	}
	if _, err := os.Stat(filepath.Join(root, "Loose.mkv")); err != nil {
		t.Fatalf("planning changed the source file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "Loose", "Loose.mkv")); !os.IsNotExist(err) {
		t.Fatalf("planning created the proposed destination: err=%v", err)
	}
}
