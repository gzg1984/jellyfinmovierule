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

func TestValidMovieNFOExemptsFilenameMatch(t *testing.T) {
	root := t.TempDir()
	movieDir := filepath.Join(root, "Arrival (2016)")
	if err := os.Mkdir(movieDir, 0755); err != nil {
		t.Fatalf("create movie directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(movieDir, "Different Name.mkv"), []byte("video"), 0600); err != nil {
		t.Fatalf("create movie file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(movieDir, "movie.nfo"), []byte("<movie><title>Arrival</title></movie>"), 0600); err != nil {
		t.Fatalf("create movie NFO: %v", err)
	}

	baseline := inspectBaseline(t, root)
	if baseline.CandidateMovieCount != 1 || baseline.MovieFolders[0].Status != "candidate" ||
		len(baseline.MovieFolders[0].Issues) != 0 {
		t.Fatalf("valid movie NFO should exempt the filename match: %#v", baseline.MovieFolders[0])
	}
	rawBaseline, err := json.Marshal(baseline)
	if err != nil {
		t.Fatalf("encode baseline: %v", err)
	}
	plan, err := (Module{}).BuildPlan(destinationrules.PlanInput{Root: root, Baseline: rawBaseline})
	if err != nil {
		t.Fatalf("build plan: %v", err)
	}
	if len(plan.Items) != 0 {
		t.Fatalf("valid movie NFO should prevent filename repair proposals: %#v", plan.Items)
	}
}

func TestInvalidOrMissingNFODoesNotExemptFilenameMatch(t *testing.T) {
	tests := []struct {
		name    string
		content string
	}{
		{name: "missing"},
		{name: "malformed", content: "<movie><title>Arrival</movie>"},
		{name: "empty title", content: "<movie><title>  </title></movie>"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			movieDir := filepath.Join(root, "Arrival (2016)")
			if err := os.Mkdir(movieDir, 0755); err != nil {
				t.Fatalf("create movie directory: %v", err)
			}
			if err := os.WriteFile(filepath.Join(movieDir, "Different Name.mkv"), []byte("video"), 0600); err != nil {
				t.Fatalf("create movie file: %v", err)
			}
			if test.content != "" {
				if err := os.WriteFile(filepath.Join(movieDir, "movie.nfo"), []byte(test.content), 0600); err != nil {
					t.Fatalf("create movie NFO: %v", err)
				}
			}

			baseline := inspectBaseline(t, root)
			if baseline.CandidateMovieCount != 0 || baseline.MovieFolders[0].Status != "review" ||
				!strings.Contains(strings.Join(baseline.MovieFolders[0].Issues, " "), "未符合目录基名") {
				t.Fatalf("invalid or missing NFO should retain filename matching: %#v", baseline.MovieFolders[0])
			}
			rawBaseline, err := json.Marshal(baseline)
			if err != nil {
				t.Fatalf("encode baseline: %v", err)
			}
			plan, err := (Module{}).BuildPlan(destinationrules.PlanInput{Root: root, Baseline: rawBaseline})
			if err != nil {
				t.Fatalf("build plan: %v", err)
			}
			if len(plan.Items) != 1 || plan.Items[0].Status != destinationrules.PlanItemStatusProposed {
				t.Fatalf("invalid or missing NFO should retain filename repair proposals: %#v", plan.Items)
			}
		})
	}
}

func TestNonMovieNFOIsNotSubjectToMovieFilenameMatching(t *testing.T) {
	root := t.TempDir()
	movieDir := filepath.Join(root, "Arrival (2016)")
	if err := os.Mkdir(movieDir, 0755); err != nil {
		t.Fatalf("create media directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(movieDir, "Different Name.mkv"), []byte("video"), 0600); err != nil {
		t.Fatalf("create video file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(movieDir, "tvshow.nfo"), []byte("<tvshow><title>Arrival</title></tvshow>"), 0600); err != nil {
		t.Fatalf("create non-movie NFO: %v", err)
	}

	baseline := inspectBaseline(t, root)
	if baseline.MovieFolders[0].Status != "candidate" ||
		strings.Contains(strings.Join(baseline.MovieFolders[0].Issues, " "), "未符合目录基名") {
		t.Fatalf("non-movie NFO should bypass movie filename matching: %#v", baseline.MovieFolders[0])
	}
	rawBaseline, err := json.Marshal(baseline)
	if err != nil {
		t.Fatalf("encode baseline: %v", err)
	}
	plan, err := (Module{}).BuildPlan(destinationrules.PlanInput{Root: root, Baseline: rawBaseline})
	if err != nil {
		t.Fatalf("build plan: %v", err)
	}
	if len(plan.Items) != 0 {
		t.Fatalf("non-movie NFO should not produce movie filename repairs: %#v", plan.Items)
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
	wantIssues := []string{
		"影片文件 \"Example Series S01E01.mkv\" 未符合目录基名 \"Season 01\"",
		"检测到疑似连续剧集命名；Jellyfin 电影目录适配包不处理季集结构",
		"目录中未发现 NFO 伴随文件",
	}
	if strings.Join(baseline.MovieFolders[0].Issues, "\n") != strings.Join(wantIssues, "\n") {
		t.Fatalf("inspection rules should retain their registered issue order: %#v", baseline.MovieFolders[0].Issues)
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

func TestBuildPlanPreservesRootAndFolderRuleOrder(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"Zeta.mkv", "Alpha.mp4"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("video"), 0600); err != nil {
			t.Fatalf("create root video: %v", err)
		}
	}
	movieDir := filepath.Join(root, "The Movie")
	if err := os.Mkdir(movieDir, 0755); err != nil {
		t.Fatalf("create movie directory: %v", err)
	}
	for _, name := range []string{"wrong-b.mkv", "wrong-a.mkv"} {
		if err := os.WriteFile(filepath.Join(movieDir, name), []byte("video"), 0600); err != nil {
			t.Fatalf("create mismatched movie file: %v", err)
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
	wantSources := []string{
		filepath.Join(root, "Alpha.mp4"),
		filepath.Join(root, "Zeta.mkv"),
		filepath.Join(movieDir, "wrong-a.mkv"),
		filepath.Join(movieDir, "wrong-b.mkv"),
	}
	if len(plan.Items) != len(wantSources) {
		t.Fatalf("unexpected plan item count: %#v", plan.Items)
	}
	for i, item := range plan.Items {
		if item.Source != wantSources[i] {
			t.Errorf("plan item %d source = %q, want %q", i, item.Source, wantSources[i])
		}
	}
	if plan.Items[2].Status != destinationrules.PlanItemStatusManual ||
		plan.Items[3].Status != destinationrules.PlanItemStatusManual {
		t.Fatalf("multiple mismatched videos must remain manual review items: %#v", plan.Items[2:])
	}
}

func TestPosterSelectionUsesRegisteredPriority(t *testing.T) {
	imageFiles := []string{"The Movie.jpg", "folder.png", "cover.webp", "poster.jpg", "Movie.mkv.png"}
	if got := selectPosterFile("The Movie", []string{"Movie.mkv"}, imageFiles); got != "poster.jpg" {
		t.Fatalf("poster rule priority = %q, want poster.jpg", got)
	}
	imageFiles = []string{"The Movie.jpg", "folder.png", "cover.webp"}
	if got := selectPosterFile("The Movie", []string{"Movie.mkv"}, imageFiles); got != "folder.png" {
		t.Fatalf("poster rule fallback priority = %q, want folder.png", got)
	}
}

func TestMediaExtensionsRemainRegistered(t *testing.T) {
	for _, filename := range []string{
		"movie.mp4", "movie.mov", "movie.mkv", "movie.avi",
		"movie.webm", "movie.wmv", "movie.rmvb", "movie.rm", "movie.MKV",
	} {
		if !isVideoFile(filename) {
			t.Errorf("expected registered video extension for %q", filename)
		}
	}
	for _, filename := range []string{"poster.jpg", "poster.jpeg", "poster.png", "poster.webp", "poster.PNG"} {
		if !isSupportedPosterImage(filename) {
			t.Errorf("expected registered poster extension for %q", filename)
		}
	}
	for _, filename := range []string{"movie.txt", "poster.gif"} {
		if isVideoFile(filename) || isSupportedPosterImage(filename) {
			t.Errorf("unexpectedly accepted unregistered media extension for %q", filename)
		}
	}
}

func TestInspectPreservesBaselineJSONShape(t *testing.T) {
	root := t.TempDir()
	movieDir := filepath.Join(root, "Movie")
	if err := os.Mkdir(movieDir, 0755); err != nil {
		t.Fatalf("create movie directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(movieDir, "Movie.mkv"), []byte("video"), 0600); err != nil {
		t.Fatalf("create movie file: %v", err)
	}
	raw, err := (Module{}).InspectDirectory(root)
	if err != nil {
		t.Fatalf("inspect directory: %v", err)
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatalf("decode baseline JSON: %v", err)
	}
	wantKeys := []string{
		"observed_at", "video_count", "candidate_movie_count", "root_video_count",
		"root_video_files", "truncated", "movie_folders", "projected_consumer_view", "interpretation",
	}
	if len(document) != len(wantKeys) {
		t.Fatalf("baseline JSON keys changed: %v", document)
	}
	for _, key := range wantKeys {
		if _, exists := document[key]; !exists {
			t.Errorf("baseline JSON is missing key %q", key)
		}
	}
	var folders []map[string]json.RawMessage
	if err := json.Unmarshal(document["movie_folders"], &folders); err != nil {
		t.Fatalf("decode movie folder JSON: %v", err)
	}
	wantFolderKeys := []string{"relative_path", "video_files", "status", "issues", "primary_images"}
	if len(folders) != 1 || len(folders[0]) != len(wantFolderKeys) {
		t.Fatalf("movie folder JSON keys changed: %v", folders)
	}
	for _, key := range wantFolderKeys {
		if _, exists := folders[0][key]; !exists {
			t.Errorf("movie folder JSON is missing key %q", key)
		}
	}
}
