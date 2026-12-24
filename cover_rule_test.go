package jellyfinmovie

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	destinationrules "github.com/gzg1984/destination-rule-protocol"
)

func TestSelectJellyfinPrimaryImageMatchesProviderOrder(t *testing.T) {
	tests := []struct {
		name  string
		video string
		mixed bool
		files []primaryImageFile
		want  string
	}{
		{
			name:  "video name precedes poster and uses extension order",
			video: "Film.mkv",
			files: []primaryImageFile{
				{name: "Film.jpg", size: 1},
				{name: "Film.png", size: 1},
				{name: "poster.png", size: 1},
			},
			want: "Film.png",
		},
		{
			name:  "poster suffix precedes folder suffix",
			video: "Film.mkv",
			files: []primaryImageFile{
				{name: "Film-folder.png", size: 1},
				{name: "Film-poster.jpg", size: 1},
			},
			want: "Film-poster.jpg",
		},
		{
			name:  "empty video-named image is ignored",
			video: "Film.mkv",
			files: []primaryImageFile{
				{name: "Film.png", size: 0},
				{name: "poster.jpg", size: 1},
			},
			want: "poster.jpg",
		},
		{
			name:  "plain poster is ignored in mixed folders",
			video: "Film.mkv",
			mixed: true,
			files: []primaryImageFile{{name: "poster.jpg", size: 1}},
		},
		{
			name:  "candidate matching is case insensitive",
			video: "Film.mkv",
			files: []primaryImageFile{{name: "fIlM-PoStEr.JpG", size: 1}},
			want:  "fIlM-PoStEr.JpG",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := selectJellyfinPrimaryImage(test.video, test.mixed, test.files)
			if test.want == "" {
				if got != nil {
					t.Fatalf("selected %q, want no image", got.name)
				}
				return
			}
			if got == nil || got.name != test.want {
				t.Fatalf("selected %#v, want %q", got, test.want)
			}
		})
	}
}

func TestPosterRatioUsesTwoPercentRelativeTolerance(t *testing.T) {
	for _, ratio := range []float64{2.0 / 3.0, 0.6533333333333333, 0.68} {
		if !isPosterRatio(ratio) {
			t.Errorf("ratio %0.12f should be within the 2%% threshold", ratio)
		}
	}
	for _, ratio := range []float64{0.653, 0.680001, 1.0} {
		if isPosterRatio(ratio) {
			t.Errorf("ratio %0.12f should be outside the 2%% threshold", ratio)
		}
	}
}

func TestAssessSleeveCropsFrontPanelFromBarcodeOrientation(t *testing.T) {
	img := decodeSleeveFixture(t, "left")
	bounds := img.Bounds()
	crop, status := assessSleeve(img, bounds.Dx(), bounds.Dy())
	if status != sleeveConfirmed || crop == nil {
		t.Fatalf("sleeve assessment = %q, %v; want confirmed crop", status, crop)
	}
	if crop.X < 780 || crop.X+crop.Width > bounds.Dx() ||
		crop.Y != 0 || crop.Height != bounds.Dy() {
		t.Fatalf("crop rectangle is outside the right/front panel: %#v", crop)
	}
	if !isPosterRatio(float64(crop.Width) / float64(crop.Height)) {
		t.Fatalf("crop ratio = %0.6f, want 2:3 within tolerance", float64(crop.Width)/float64(crop.Height))
	}

	mirrored := decodeSleeveFixture(t, "right")
	mirrorBounds := mirrored.Bounds()
	mirrorCrop, mirrorStatus := assessSleeve(mirrored, mirrorBounds.Dx(), mirrorBounds.Dy())
	if mirrorStatus != sleeveConfirmed || mirrorCrop == nil || mirrorCrop.X+mirrorCrop.Width > 704 {
		t.Fatalf("mirrored sleeve should crop its left/front panel: %q, %#v", mirrorStatus, mirrorCrop)
	}
}

func TestAssessSleeveDoesNotGuessDirectionWithoutBarcodeEvidence(t *testing.T) {
	img := decodeSleeveFixture(t, "")
	bounds := img.Bounds()
	crop, status := assessSleeve(img, bounds.Dx(), bounds.Dy())
	if status != sleeveUncertain || crop != nil {
		t.Fatalf("direction-ambiguous sleeve = %q, %#v; want no crop", status, crop)
	}
}

func TestBuildPlanCropsAlternatePrimaryWithoutChangingSource(t *testing.T) {
	root, movieDir := createMovieFixture(t, "Arrival (2016)", "Arrival (2016).mkv")
	source := filepath.Join(movieDir, "poster.png")
	sourceBytes := writeSleeveFixture(t, source, "left")

	baseline := inspectBaseline(t, root)
	primary := baseline.MovieFolders[0].PrimaryImages[0]
	if primary.File != "poster.png" || primary.Width != 1490 || primary.Height != 1000 ||
		primary.AspectRatio != 1.49 || primary.SleeveStatus != sleeveConfirmed ||
		primary.CropRectangle == nil || primary.SourceSHA256 == "" {
		t.Fatalf("baseline does not record the winning image analysis: %#v", primary)
	}
	plan := buildPlanForTest(t, root)
	if len(plan.Items) != 1 {
		t.Fatalf("plan items = %#v, want one crop proposal", plan.Items)
	}
	item := plan.Items[0]
	destination := filepath.Join(movieDir, "Arrival (2016).png")
	if item.Status != destinationrules.PlanItemStatusProposed || len(item.Actions) != 1 {
		t.Fatalf("alternate winner plan = %#v", item)
	}
	action := item.Actions[0]
	if action.Type != destinationrules.ActionTypeImageCrop ||
		action.Source != source || action.Destination != destination ||
		action.ImageTransform == nil || action.ImageTransform.Crop == nil ||
		action.ImageTransform.Crop.Mode != destinationrules.ImageCropModeRectangle {
		t.Fatalf("unexpected crop action: %#v", action)
	}
	if got, err := os.ReadFile(source); err != nil || !bytes.Equal(got, sourceBytes) {
		t.Fatalf("BuildPlan changed the source image: err=%v", err)
	}
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatalf("BuildPlan created the crop destination: err=%v", err)
	}
}

func TestBuildPlanUsesOnlyWinningPrimaryImage(t *testing.T) {
	root, movieDir := createMovieFixture(t, "Film", "Film.mkv")
	winningPoster := image.NewRGBA(image.Rect(0, 0, 600, 900))
	for y := 0; y < 900; y++ {
		for x := 0; x < 600; x++ {
			winningPoster.Set(x, y, color.RGBA{R: 20, G: 40, B: 80, A: 255})
		}
	}
	file, err := os.Create(filepath.Join(movieDir, "Film.png"))
	if err != nil {
		t.Fatalf("create video-named poster: %v", err)
	}
	if err := png.Encode(file, winningPoster); err != nil {
		t.Fatalf("encode video-named poster: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close video-named poster: %v", err)
	}
	writeSleeveFixture(t, filepath.Join(movieDir, "poster.jpg"), "left")

	baseline := inspectBaseline(t, root)
	if got := baseline.MovieFolders[0].PrimaryImages[0]; got.File != "Film.png" || got.Status != primaryImageRatioMatch {
		t.Fatalf("winning Primary image = %#v, want the 2:3 video-named image", got)
	}
	plan := buildPlanForTest(t, root)
	if len(plan.Items) != 0 {
		t.Fatalf("unselected Sleeve image must not produce a plan: %#v", plan.Items)
	}
}

func TestBuildPlanDoesNotOverwriteExistingAlternateCropTarget(t *testing.T) {
	root, movieDir := createMovieFixture(t, "Film", "Film.mkv")
	writeSleeveFixture(t, filepath.Join(movieDir, "Film-poster.png"), "left")
	if err := os.WriteFile(filepath.Join(movieDir, "Film.png"), nil, 0600); err != nil {
		t.Fatalf("create occupied target: %v", err)
	}
	plan := buildPlanForTest(t, root)
	if len(plan.Items) != 1 || plan.Items[0].Status != destinationrules.PlanItemStatusManual ||
		len(plan.Items[0].Actions) != 0 {
		t.Fatalf("existing target should remain manual without an overwrite action: %#v", plan.Items)
	}
}

func TestBuildPlanArchivesVideoNamedSleeveAndDeletesOnlyVerifiedDuplicate(t *testing.T) {
	root, movieDir := createMovieFixture(t, "Arrival (2016)", "Arrival (2016).mkv")
	source := filepath.Join(movieDir, "Arrival (2016).jpg")
	sourceBytes := writeSleeveFixture(t, source, "left")
	extraFanart := filepath.Join(movieDir, "extrafanart")
	if err := os.Mkdir(extraFanart, 0755); err != nil {
		t.Fatalf("create extrafanart: %v", err)
	}
	archive := filepath.Join(extraFanart, "Cover.Sleeve.jpg")
	if err := os.WriteFile(archive, sourceBytes, 0600); err != nil {
		t.Fatalf("create duplicate archive: %v", err)
	}
	occupiedTemp := filepath.Join(extraFanart, "Cover.Sleeve-crop.jpg")
	if err := os.WriteFile(occupiedTemp, []byte("occupied"), 0600); err != nil {
		t.Fatalf("create occupied temporary path: %v", err)
	}

	plan := buildPlanForTest(t, root)
	if len(plan.Items) != 1 {
		t.Fatalf("plan items = %#v, want one proposal", plan.Items)
	}
	actions := plan.Items[0].Actions
	if len(actions) != 3 ||
		actions[0].Type != destinationrules.ActionTypeImageCrop ||
		actions[1].Type != destinationrules.ActionTypeDeleteDuplicate ||
		actions[2].Type != destinationrules.ActionTypeMove {
		t.Fatalf("actions are not in safe execution order: %#v", actions)
	}
	if filepath.Base(actions[0].Destination) != "Cover.Sleeve-crop-2.jpg" {
		t.Fatalf("temporary target = %q, want collision-free numbered path", actions[0].Destination)
	}
	if actions[1].DuplicateFiles == nil ||
		actions[1].DuplicateFiles.KeepPath != archive ||
		actions[1].DuplicateFiles.DeletePath != source {
		t.Fatalf("duplicate action lacks strict keep/delete paths: %#v", actions[1])
	}
	if actions[2].Destination != source {
		t.Fatalf("final cover destination = %q, want original video-named path %q", actions[2].Destination, source)
	}
	raw, err := json.Marshal(actions[1])
	if err != nil {
		t.Fatalf("marshal duplicate action: %v", err)
	}
	if !strings.Contains(string(raw), `"duplicate_files":{"keep_path"`) {
		t.Fatalf("duplicate action JSON is missing strict duplicate schema: %s", raw)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("BuildPlan deleted the source image: %v", err)
	}
	if _, err := os.Stat(filepath.Join(movieDir, "extrafanart", "Cover.Sleeve-crop-2.jpg")); !os.IsNotExist(err) {
		t.Fatalf("BuildPlan created a temporary crop: err=%v", err)
	}
}

func TestBuildPlanNumbersArchiveWhenExistingSleeveDiffers(t *testing.T) {
	root, movieDir := createMovieFixture(t, "Arrival (2016)", "Arrival (2016).mkv")
	source := filepath.Join(movieDir, "Arrival (2016).jpg")
	writeSleeveFixture(t, source, "left")
	extraFanart := filepath.Join(movieDir, "extrafanart")
	if err := os.Mkdir(extraFanart, 0755); err != nil {
		t.Fatalf("create extrafanart: %v", err)
	}
	if err := os.WriteFile(filepath.Join(extraFanart, "Cover.Sleeve.jpg"), []byte("different"), 0600); err != nil {
		t.Fatalf("create conflicting archive: %v", err)
	}

	plan := buildPlanForTest(t, root)
	if len(plan.Items) != 1 || len(plan.Items[0].Actions) != 3 {
		t.Fatalf("plan = %#v, want three ordered actions", plan.Items)
	}
	if plan.Items[0].Actions[1].Type != destinationrules.ActionTypeMove ||
		filepath.Base(plan.Items[0].Actions[1].Destination) != "Cover.Sleeve-2.jpg" {
		t.Fatalf("conflicting archive should use the first numbered path: %#v", plan.Items[0].Actions[1])
	}
}

func TestBuildPlanReservesTemporaryAndArchivePathsAcrossItems(t *testing.T) {
	root, movieDir := createMovieFixture(t, "Film", "Film.mkv")
	if err := os.WriteFile(filepath.Join(movieDir, "Film-2.mkv"), []byte("second video"), 0600); err != nil {
		t.Fatalf("create second movie video: %v", err)
	}
	writeSleeveFixture(t, filepath.Join(movieDir, "Film.jpg"), "left")
	writeSleeveFixture(t, filepath.Join(movieDir, "Film-2.jpg"), "right")

	plan := buildPlanForTest(t, root)
	if len(plan.Items) != 2 {
		t.Fatalf("plan has %d items, want two distinct video covers: %#v", len(plan.Items), plan.Items)
	}
	temporaryPaths := make(map[string]struct{})
	archivePaths := make(map[string]struct{})
	for _, item := range plan.Items {
		if len(item.Actions) != 3 {
			t.Fatalf("video-named sleeve should have three actions: %#v", item.Actions)
		}
		temporaryPaths[item.Actions[0].Destination] = struct{}{}
		archivePaths[item.Actions[1].Destination] = struct{}{}
	}
	if len(temporaryPaths) != 2 || len(archivePaths) != 2 {
		t.Fatalf("plan items reused temporary or archive targets: %#v", plan.Items)
	}
}

func TestBuildPlanManualReviewsUncertainSleeveAndStaleSource(t *testing.T) {
	t.Run("uncertain direction", func(t *testing.T) {
		root, movieDir := createMovieFixture(t, "Film", "Film.mkv")
		writeSleeveFixture(t, filepath.Join(movieDir, "poster.jpg"), "")
		plan := buildPlanForTest(t, root)
		if len(plan.Items) != 1 || plan.Items[0].Status != destinationrules.PlanItemStatusManual ||
			len(plan.Items[0].Actions) != 0 {
			t.Fatalf("uncertain sleeve should have a manual item without actions: %#v", plan.Items)
		}
	})

	t.Run("stale source", func(t *testing.T) {
		root, movieDir := createMovieFixture(t, "Film", "Film.mkv")
		source := filepath.Join(movieDir, "poster.jpg")
		writeSleeveFixture(t, source, "left")
		raw, err := (Module{}).InspectDirectory(root)
		if err != nil {
			t.Fatalf("inspect directory: %v", err)
		}
		if err := os.WriteFile(source, []byte("changed after inspection"), 0600); err != nil {
			t.Fatalf("change source after inspection: %v", err)
		}
		plan, err := (Module{}).BuildPlan(destinationrules.PlanInput{Root: root, Baseline: raw})
		if err != nil {
			t.Fatalf("build plan: %v", err)
		}
		if len(plan.Items) != 1 || plan.Items[0].Status != destinationrules.PlanItemStatusManual ||
			len(plan.Items[0].Actions) != 0 {
			t.Fatalf("stale source should be manual review: %#v", plan.Items)
		}
	})

	t.Run("invalid crop rectangle", func(t *testing.T) {
		root, movieDir := createMovieFixture(t, "Film", "Film.mkv")
		writeSleeveFixture(t, filepath.Join(movieDir, "poster.jpg"), "left")
		raw, err := (Module{}).InspectDirectory(root)
		if err != nil {
			t.Fatalf("inspect directory: %v", err)
		}
		var baseline Baseline
		if err := json.Unmarshal(raw, &baseline); err != nil {
			t.Fatalf("decode baseline: %v", err)
		}
		baseline.MovieFolders[0].PrimaryImages[0].CropRectangle.X = -1
		raw, err = json.Marshal(baseline)
		if err != nil {
			t.Fatalf("encode modified baseline: %v", err)
		}
		plan, err := (Module{}).BuildPlan(destinationrules.PlanInput{Root: root, Baseline: raw})
		if err != nil {
			t.Fatalf("build plan: %v", err)
		}
		if len(plan.Items) != 1 || plan.Items[0].Status != destinationrules.PlanItemStatusManual ||
			len(plan.Items[0].Actions) != 0 {
			t.Fatalf("invalid crop rectangle should remain manual: %#v", plan.Items)
		}
	})
}

func TestBuildPlanSkipsUnsupportedWinningImageFormat(t *testing.T) {
	root, movieDir := createMovieFixture(t, "Film", "Film.mkv")
	if err := os.WriteFile(filepath.Join(movieDir, "Film.webp"), []byte("not decoded by image actions"), 0600); err != nil {
		t.Fatalf("create webp candidate: %v", err)
	}
	plan := buildPlanForTest(t, root)
	if len(plan.Items) != 0 {
		t.Fatalf("unsupported winning image format should yield an empty cover plan: %#v", plan.Items)
	}
}

func createMovieFixture(t *testing.T, folderName, videoName string) (string, string) {
	t.Helper()
	root := t.TempDir()
	movieDir := filepath.Join(root, folderName)
	if err := os.Mkdir(movieDir, 0755); err != nil {
		t.Fatalf("create movie directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(movieDir, videoName), []byte("video"), 0600); err != nil {
		t.Fatalf("create movie video: %v", err)
	}
	return root, movieDir
}

func buildPlanForTest(t *testing.T, root string) destinationrules.Plan {
	t.Helper()
	raw, err := (Module{}).InspectDirectory(root)
	if err != nil {
		t.Fatalf("inspect directory: %v", err)
	}
	plan, err := (Module{}).BuildPlan(destinationrules.PlanInput{Root: root, Baseline: raw})
	if err != nil {
		t.Fatalf("build plan: %v", err)
	}
	return plan
}

func writeSleeveFixture(t *testing.T, path, barcodeSide string) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1490, 1000))
	leftColor := color.RGBA{R: 180, G: 180, B: 180, A: 255}
	spineColor := color.RGBA{R: 35, G: 35, B: 35, A: 255}
	rightColor := color.RGBA{R: 80, G: 130, B: 190, A: 255}
	for y := 0; y < 1000; y++ {
		for x := 0; x < 1490; x++ {
			switch {
			case x < 704:
				img.Set(x, y, leftColor)
			case x < 780:
				img.Set(x, y, spineColor)
			default:
				img.Set(x, y, rightColor)
			}
		}
	}
	for _, x := range []int{704, 780} {
		for y := 0; y < 1000; y++ {
			for offset := 0; offset < 4; offset++ {
				img.Set(x+offset, y, color.Black)
			}
		}
	}
	if barcodeSide != "" {
		startX := 100
		if barcodeSide == "right" {
			startX = 900
		}
		barWidths := []int{5, 11, 4, 8, 3, 13, 5, 7, 4, 10, 3, 12, 5, 8, 4, 11, 3, 9, 5, 12}
		x := startX
		for index, barWidth := range barWidths {
			value := color.Black
			if index%2 == 1 {
				value = color.White
			}
			for bar := 0; bar < barWidth; bar++ {
				for y := 700; y < 870; y++ {
					img.Set(x+bar, y, value)
				}
			}
			x += barWidth + 4
		}
	}
	var buffer bytes.Buffer
	if strings.EqualFold(filepath.Ext(path), ".jpg") || strings.EqualFold(filepath.Ext(path), ".jpeg") {
		if err := jpeg.Encode(&buffer, img, &jpeg.Options{Quality: 95}); err != nil {
			t.Fatalf("encode JPEG sleeve fixture: %v", err)
		}
	} else if err := png.Encode(&buffer, img); err != nil {
		t.Fatalf("encode PNG sleeve fixture: %v", err)
	}
	if err := os.WriteFile(path, buffer.Bytes(), 0600); err != nil {
		t.Fatalf("write sleeve fixture: %v", err)
	}
	return buffer.Bytes()
}

func decodeSleeveFixture(t *testing.T, barcodeSide string) image.Image {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sleeve.png")
	writeSleeveFixture(t, path, barcodeSide)
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open sleeve fixture: %v", err)
	}
	defer file.Close()
	img, err := png.Decode(file)
	if err != nil {
		t.Fatalf("decode sleeve fixture: %v", err)
	}
	return img
}
