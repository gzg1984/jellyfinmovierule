package jellyfinmovie

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	destinationrules "github.com/gzg1984/destination-rule-protocol"
)

const (
	posterRatioTolerance = 0.02
	maxCoverImagePixels  = 40000000

	primaryImageMissing           = "missing"
	primaryImageUnsupportedFormat = "unsupported_format"
	primaryImageUnreadable        = "unreadable"
	primaryImageTooLarge          = "too_large"
	primaryImageRatioMatch        = "ratio_match"
	primaryImageRatioMismatch     = "ratio_mismatch"

	sleeveNotChecked = "not_checked"
	sleeveNotFound   = "not_sleeve"
	sleeveUncertain  = "uncertain"
	sleeveConfirmed  = "confirmed"
)

var jellyfinPrimaryImageExtensions = []string{
	".png", ".jpg", ".jpeg", ".webp", ".tbn", ".gif", ".svg",
}

var jellyfinMoviePrimaryNames = []string{
	"poster", "folder", "cover", "default", "movie",
}

type primaryImageFile struct {
	name string
	size int64
}

type CropRectangle struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

type PrimaryImagePreview struct {
	VideoFile     string         `json:"video_file"`
	File          string         `json:"file,omitempty"`
	Status        string         `json:"status"`
	Width         int            `json:"width,omitempty"`
	Height        int            `json:"height,omitempty"`
	AspectRatio   float64        `json:"aspect_ratio,omitempty"`
	SourceSHA256  string         `json:"source_sha256,omitempty"`
	SleeveStatus  string         `json:"sleeve_status,omitempty"`
	CropRectangle *CropRectangle `json:"crop_rectangle,omitempty"`
	Issue         string         `json:"issue,omitempty"`
}

type grayRaster struct {
	width  int
	height int
	pixels []uint8
}

func isJellyfinPrimaryImage(filename string) bool {
	return hasRegisteredExtension(filepath.Ext(filename), jellyfinPrimaryImageExtensions)
}

func isTransformableCover(filename string) bool {
	extension := strings.ToLower(filepath.Ext(filename))
	return extension == ".jpg" || extension == ".jpeg" || extension == ".png"
}

func selectJellyfinPrimaryImage(videoFile string, mixedFolder bool, files []primaryImageFile) *primaryImageFile {
	return selectJellyfinPrimaryImageFromLookup(videoFile, mixedFolder, makeJellyfinPrimaryImageLookup(files))
}

type jellyfinPrimaryImageLookup map[string]primaryImageFile

func makeJellyfinPrimaryImageLookup(files []primaryImageFile) jellyfinPrimaryImageLookup {
	sortedFiles := append([]primaryImageFile(nil), files...)
	sort.Slice(sortedFiles, func(i, j int) bool {
		left, right := strings.ToLower(sortedFiles[i].name), strings.ToLower(sortedFiles[j].name)
		if left == right {
			return sortedFiles[i].name < sortedFiles[j].name
		}
		return left < right
	})
	lookup := make(jellyfinPrimaryImageLookup, len(sortedFiles))
	for _, file := range sortedFiles {
		if file.size <= 0 {
			continue
		}
		extension := strings.ToLower(filepath.Ext(file.name))
		stem := strings.ToLower(strings.TrimSuffix(file.name, filepath.Ext(file.name)))
		key := stem + "\x00" + extension
		if _, exists := lookup[key]; !exists {
			lookup[key] = file
		}
	}
	return lookup
}

func selectJellyfinPrimaryImageFromLookup(videoFile string, mixedFolder bool, lookup jellyfinPrimaryImageLookup) *primaryImageFile {
	videoStem := strings.TrimSuffix(videoFile, filepath.Ext(videoFile))
	candidateNames := []string{videoStem}
	for _, name := range jellyfinMoviePrimaryNames {
		candidateNames = append(candidateNames, videoStem+"-"+name)
	}
	if !mixedFolder {
		candidateNames = append(candidateNames, jellyfinMoviePrimaryNames...)
	}

	for _, candidate := range candidateNames {
		for _, extension := range jellyfinPrimaryImageExtensions {
			key := strings.ToLower(candidate) + "\x00" + extension
			if file, exists := lookup[key]; exists {
				selected := file
				return &selected
			}
		}
	}
	return nil
}

func inspectPrimaryImages(directory string, videoFiles []string, imageFiles []primaryImageFile) ([]PrimaryImagePreview, error) {
	images := make([]PrimaryImagePreview, 0, len(videoFiles))
	mixedFolder := len(videoFiles) > 1
	lookup := makeJellyfinPrimaryImageLookup(imageFiles)
	for _, videoFile := range videoFiles {
		preview := PrimaryImagePreview{
			VideoFile:    videoFile,
			Status:       primaryImageMissing,
			SleeveStatus: sleeveNotChecked,
			Issue:        "未找到 Jellyfin Primary 候选图片",
		}
		selected := selectJellyfinPrimaryImageFromLookup(videoFile, mixedFolder, lookup)
		if selected == nil {
			images = append(images, preview)
			continue
		}
		preview.File = selected.name
		if !isTransformableCover(selected.name) {
			preview.Status = primaryImageUnsupportedFormat
			preview.Issue = "胜出图片格式暂不受图像动作支持"
			images = append(images, preview)
			continue
		}

		path := filepath.Join(directory, selected.name)
		config, format, configErr, err := readPrimaryImageConfig(path)
		if err != nil {
			return nil, err
		}
		if configErr != nil {
			preview.Status = primaryImageUnreadable
			preview.Issue = "胜出图片无法解析：" + configErr.Error()
			images = append(images, preview)
			continue
		}
		if !imageFormatMatchesExtension(selected.name, format) {
			preview.Status = primaryImageUnreadable
			preview.Issue = "胜出图片内容格式与扩展名不一致"
			images = append(images, preview)
			continue
		}
		preview.Width = config.Width
		preview.Height = config.Height
		if config.Width <= 0 || config.Height <= 0 {
			preview.Status = primaryImageUnreadable
			preview.Issue = "胜出图片尺寸无效"
			images = append(images, preview)
			continue
		}
		preview.AspectRatio = float64(config.Width) / float64(config.Height)
		if isPosterRatio(preview.AspectRatio) {
			preview.Status = primaryImageRatioMatch
			images = append(images, preview)
			continue
		}
		if int64(config.Width) > maxCoverImagePixels/int64(config.Height) {
			preview.Status = primaryImageTooLarge
			preview.SleeveStatus = sleeveUncertain
			preview.Issue = "胜出图片尺寸无效或超过安全分析上限"
			images = append(images, preview)
			continue
		}

		decoded, decodedFormat, hash, decodeErr, err := decodePrimaryImage(path)
		if err != nil {
			return nil, err
		}
		if decodeErr != nil {
			preview.Status = primaryImageUnreadable
			preview.Issue = "胜出图片无法解析：" + decodeErr.Error()
			images = append(images, preview)
			continue
		}
		if decodedFormat != format {
			preview.Status = primaryImageUnreadable
			preview.Issue = "胜出图片在读取期间发生变化"
			images = append(images, preview)
			continue
		}
		if decoded.Bounds().Dx() != config.Width || decoded.Bounds().Dy() != config.Height {
			preview.Status = primaryImageUnreadable
			preview.Issue = "胜出图片尺寸在读取期间发生变化"
			images = append(images, preview)
			continue
		}
		preview.SourceSHA256 = hash
		preview.Status = primaryImageRatioMismatch
		preview.CropRectangle, preview.SleeveStatus = assessSleeve(decoded, config.Width, config.Height)
		switch preview.SleeveStatus {
		case sleeveConfirmed:
			preview.Issue = ""
		case sleeveNotFound:
			preview.Issue = "比例不符合 2:3，且图片结构不符合展开封面特征"
		default:
			preview.Issue = "比例不符合 2:3，但无法可靠确认展开封面方向或分区；不生成自动裁剪方案"
		}
		images = append(images, preview)
	}
	return images, nil
}

func readPrimaryImageConfig(path string) (image.Config, string, error, error) {
	file, err := os.Open(path)
	if err != nil {
		return image.Config{}, "", nil, err
	}
	config, format, decodeErr := image.DecodeConfig(file)
	closeErr := file.Close()
	if decodeErr != nil {
		return image.Config{}, "", decodeErr, nil
	}
	if closeErr != nil {
		return image.Config{}, "", nil, closeErr
	}
	return config, format, nil, nil
}

func decodePrimaryImage(path string) (image.Image, string, string, error, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, "", "", nil, err
	}
	hash := sha256.New()
	decoded, format, decodeErr := image.Decode(io.TeeReader(file, hash))
	if decodeErr != nil {
		_ = file.Close()
		return nil, "", "", decodeErr, nil
	}
	if _, err := io.Copy(hash, file); err != nil {
		_ = file.Close()
		return nil, "", "", nil, err
	}
	closeErr := file.Close()
	if closeErr != nil {
		return nil, "", "", nil, closeErr
	}
	return decoded, format, hex.EncodeToString(hash.Sum(nil)), nil, nil
}

func imageFormatMatchesExtension(filename, format string) bool {
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".jpg", ".jpeg":
		return format == "jpeg"
	case ".png":
		return format == "png"
	default:
		return false
	}
}

func hashFileSHA256(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func isPosterRatio(ratio float64) bool {
	target := 2.0 / 3.0
	return ratio >= target*(1-posterRatioTolerance)-1e-12 &&
		ratio <= target*(1+posterRatioTolerance)+1e-12
}

func assessSleeve(source image.Image, width, height int) (*CropRectangle, string) {
	ratio := float64(width) / float64(height)
	if ratio < 1.40 || ratio > 1.60 {
		return nil, sleeveNotFound
	}

	raster := makeGrayRaster(source)
	left, right, found := findSleevePanels(raster)
	if !found {
		return nil, sleeveUncertain
	}
	leftHasBarcode := hasBarcodeLikeRegion(raster, left[0], left[1])
	rightHasBarcode := hasBarcodeLikeRegion(raster, right[0], right[1])
	if leftHasBarcode == rightHasBarcode {
		return nil, sleeveUncertain
	}

	front := right
	if rightHasBarcode {
		front = left
	}
	panelX0 := int(math.Round(float64(front[0]) * float64(width) / float64(raster.width)))
	panelX1 := int(math.Round(float64(front[1]) * float64(width) / float64(raster.width)))
	cropWidth := int(math.Round(float64(height) * 2.0 / 3.0))
	panelWidth := panelX1 - panelX0
	panelRatio := float64(panelWidth) / float64(height)
	if panelRatio < 0.66 || panelRatio > 0.75 || cropWidth <= 0 || cropWidth > panelWidth {
		return nil, sleeveUncertain
	}
	crop := &CropRectangle{
		X:      panelX0 + (panelWidth-cropWidth)/2,
		Y:      0,
		Width:  cropWidth,
		Height: height,
	}
	if crop.X < 0 || crop.X+crop.Width > width ||
		!isPosterRatio(float64(crop.Width)/float64(crop.Height)) {
		return nil, sleeveUncertain
	}
	return crop, sleeveConfirmed
}

func makeGrayRaster(source image.Image) grayRaster {
	bounds := source.Bounds()
	sourceWidth, sourceHeight := bounds.Dx(), bounds.Dy()
	scale := math.Min(1, math.Min(768/float64(sourceWidth), 768/float64(sourceHeight)))
	width := maxInt(3, int(math.Round(float64(sourceWidth)*scale)))
	height := maxInt(3, int(math.Round(float64(sourceHeight)*scale)))
	raster := grayRaster{
		width:  width,
		height: height,
		pixels: make([]uint8, width*height),
	}
	for y := 0; y < height; y++ {
		sourceY := bounds.Min.Y + y*sourceHeight/height
		for x := 0; x < width; x++ {
			sourceX := bounds.Min.X + x*sourceWidth/width
			gray := color.GrayModel.Convert(source.At(sourceX, sourceY)).(color.Gray)
			raster.pixels[y*width+x] = gray.Y
		}
	}
	return raster
}

func findSleevePanels(raster grayRaster) ([2]int, [2]int, bool) {
	leftCandidates := make([]struct {
		x     int
		score float64
	}, 0)
	for x := int(math.Ceil(float64(raster.width) * 0.45)); x <= int(math.Floor(float64(raster.width)*0.49)); x++ {
		leftCandidates = append(leftCandidates, struct {
			x     int
			score float64
		}{x: x, score: verticalBoundaryScore(raster, x)})
	}
	rightCandidates := make([]struct {
		x     int
		score float64
	}, 0)
	for x := int(math.Ceil(float64(raster.width) * 0.51)); x <= int(math.Floor(float64(raster.width)*0.55)); x++ {
		rightCandidates = append(rightCandidates, struct {
			x     int
			score float64
		}{x: x, score: verticalBoundaryScore(raster, x)})
	}

	var bestLeft, bestRight [2]int
	bestCombined := 0.0
	for _, left := range leftCandidates {
		for _, right := range rightCandidates {
			leftRatio := float64(left.x) / float64(raster.width)
			spineRatio := float64(right.x-left.x) / float64(raster.width)
			rightRatio := float64(raster.width-right.x) / float64(raster.width)
			if leftRatio < 0.45 || leftRatio > 0.49 ||
				spineRatio < 0.025 || spineRatio > 0.06 ||
				rightRatio < 0.45 || rightRatio > 0.49 {
				continue
			}
			combined := left.score + right.score
			if left.score >= 0.70 && right.score >= 0.70 && combined > bestCombined {
				bestLeft = [2]int{0, left.x}
				bestRight = [2]int{right.x, raster.width}
				bestCombined = combined
			}
		}
	}
	if bestCombined == 0 {
		return [2]int{}, [2]int{}, false
	}
	return bestLeft, bestRight, true
}

func verticalBoundaryScore(raster grayRaster, x int) float64 {
	if x < 2 || x+2 >= raster.width {
		return 0
	}
	startY := raster.height / 20
	endY := raster.height - startY
	samples := 48
	hits := 0
	for sample := 0; sample < samples; sample++ {
		y := startY + sample*(endY-startY-1)/samples
		left := int(raster.pixels[y*raster.width+x-2])
		right := int(raster.pixels[y*raster.width+x+2])
		if absInt(left-right) >= 45 {
			hits++
		}
	}
	return float64(hits) / float64(samples)
}

func hasBarcodeLikeRegion(raster grayRaster, panelStart, panelEnd int) bool {
	panelWidth := panelEnd - panelStart
	if panelWidth < 20 {
		return false
	}
	for _, widthRatio := range []float64{0.25, 0.35, 0.45, 0.55} {
		windowWidth := int(float64(panelWidth) * widthRatio)
		if windowWidth < 12 {
			continue
		}
		for _, heightRatio := range []float64{0.08, 0.12, 0.18} {
			windowHeight := int(float64(raster.height) * heightRatio)
			if windowHeight < 5 {
				continue
			}
			for _, xRatio := range []float64{0.05, 0.25, 0.50, 0.75, 0.95} {
				startX := panelStart + int(float64(panelWidth-windowWidth)*xRatio)
				if startX < panelStart || startX+windowWidth > panelEnd {
					continue
				}
				for _, yRatio := range []float64{0.58, 0.68, 0.78} {
					startY := int(float64(raster.height-windowHeight) * yRatio)
					if startY < raster.height/2 || startY+windowHeight > raster.height {
						continue
					}
					if barcodeWindow(raster, startX, startY, windowWidth, windowHeight) {
						return true
					}
				}
			}
		}
	}
	return false
}

func barcodeWindow(raster grayRaster, x, y, width, height int) bool {
	rowSamples := minInt(24, height)
	stableEdges := make([]int, width-1)
	denseRows := 0
	for row := 0; row < rowSamples; row++ {
		sampleY := y + row*height/rowSamples
		edges := 0
		for offset := 0; offset < width-1; offset++ {
			left := int(raster.pixels[sampleY*raster.width+x+offset])
			right := int(raster.pixels[sampleY*raster.width+x+offset+1])
			if absInt(left-right) >= 70 {
				edges++
				stableEdges[offset]++
			}
		}
		if edges >= maxInt(6, width/12) {
			denseRows++
		}
	}
	if denseRows < rowSamples*3/4 {
		return false
	}
	consistentEdges := 0
	for _, count := range stableEdges {
		if count >= rowSamples*3/4 {
			consistentEdges++
		}
	}
	return consistentEdges >= 6
}

func registerCoverImagePlanRule(registry *ruleRegistry) {
	registry.registerFolderPlanRule(folderPlanRule{
		name:  "primary-cover-ratio",
		apply: proposePrimaryCoverPlans,
	})
}

func proposePrimaryCoverPlans(context *folderPlanContext) error {
	if context.folder.Status != "candidate" {
		return nil
	}
	seenSources := make(map[string]struct{})
	for _, preview := range context.folder.PrimaryImages {
		if preview.Status == primaryImageMissing || preview.Status == primaryImageUnsupportedFormat ||
			preview.Status == primaryImageRatioMatch {
			continue
		}
		if !isTransformableCover(preview.File) {
			continue
		}
		source, err := primaryImageSourcePath(context.folderPath, preview.File)
		if err != nil {
			return err
		}
		key := strings.ToLower(filepath.Clean(source))
		if _, seen := seenSources[key]; seen {
			continue
		}
		seenSources[key] = struct{}{}

		if preview.Status == primaryImageUnreadable || preview.Status == primaryImageTooLarge {
			addManualCoverReview(context, source, preview.Issue)
			continue
		}
		if preview.Status != primaryImageRatioMismatch {
			continue
		}
		if preview.SleeveStatus != sleeveConfirmed || preview.CropRectangle == nil {
			addManualCoverReview(context, source, preview.Issue)
			continue
		}
		if !validCropRectangle(preview.CropRectangle, preview.Width, preview.Height) {
			addManualCoverReview(context, source, "基线中的裁剪矩形无效；请重新扫描后再生成计划")
			continue
		}
		videoStem, err := safeVideoStem(preview.VideoFile)
		if err != nil {
			return err
		}
		unchanged, err := matchesRecordedSource(source, preview)
		if err != nil {
			return err
		}
		if !unchanged {
			addManualCoverReview(context, source, "胜出图片自检查后已变化；请重新扫描后再生成裁剪计划")
			continue
		}

		if isVideoNamedPrimary(preview) {
			if err := proposeVideoNamedSleevePlan(context, preview, source); err != nil {
				return err
			}
			continue
		}
		if err := proposeAlternatePrimarySleevePlan(context, preview, source, videoStem); err != nil {
			return err
		}
	}
	return nil
}

func primaryImageSourcePath(folderPath, filename string) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(filename))
	if filepath.IsAbs(clean) || clean == "." || clean == ".." ||
		strings.HasPrefix(clean, ".."+string(filepath.Separator)) || filepath.Base(clean) != clean {
		return "", fmt.Errorf("Jellyfin Primary 图片路径无效：%q", filename)
	}
	return filepath.Join(folderPath, clean), nil
}

func matchesRecordedSource(source string, preview PrimaryImagePreview) (bool, error) {
	info, err := os.Lstat(source)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || preview.SourceSHA256 == "" {
		return false, nil
	}
	hash, err := hashFileSHA256(source)
	if err != nil {
		return false, err
	}
	if hash != preview.SourceSHA256 {
		return false, nil
	}
	config, format, decodeErr, err := readPrimaryImageConfig(source)
	if err != nil {
		return false, err
	}
	if decodeErr != nil || !imageFormatMatchesExtension(preview.File, format) ||
		config.Width != preview.Width || config.Height != preview.Height {
		return false, nil
	}
	return true, nil
}

func validCropRectangle(rectangle *CropRectangle, sourceWidth, sourceHeight int) bool {
	if rectangle == nil || sourceWidth <= 0 || sourceHeight <= 0 ||
		rectangle.X < 0 || rectangle.Y < 0 || rectangle.Width <= 0 || rectangle.Height <= 0 {
		return false
	}
	if rectangle.X > sourceWidth || rectangle.Width > sourceWidth-rectangle.X ||
		rectangle.Y > sourceHeight || rectangle.Height > sourceHeight-rectangle.Y {
		return false
	}
	return isPosterRatio(float64(rectangle.Width) / float64(rectangle.Height))
}

func isVideoNamedPrimary(preview PrimaryImagePreview) bool {
	videoStem := strings.TrimSuffix(preview.VideoFile, filepath.Ext(preview.VideoFile))
	imageStem := strings.TrimSuffix(filepath.Base(preview.File), filepath.Ext(preview.File))
	return strings.EqualFold(videoStem, imageStem)
}

func safeVideoStem(filename string) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(filename))
	if filepath.IsAbs(clean) || clean == "." || clean == ".." ||
		strings.HasPrefix(clean, ".."+string(filepath.Separator)) || filepath.Base(clean) != clean {
		return "", fmt.Errorf("视频文件路径无效：%q", filename)
	}
	stem := strings.TrimSuffix(clean, filepath.Ext(clean))
	if stem == "" {
		return "", fmt.Errorf("视频文件名无效：%q", filename)
	}
	return stem, nil
}

func addManualCoverReview(context *folderPlanContext, source, reason string) {
	context.planContext.addItem(destinationrules.PlanItem{
		Source:      source,
		CurrentPath: source,
		Reason:      reason,
		Status:      destinationrules.PlanItemStatusManual,
	})
}

func proposeAlternatePrimarySleevePlan(context *folderPlanContext, preview PrimaryImagePreview, source, videoStem string) error {
	destination := filepath.Join(context.folderPath, videoStem+filepath.Ext(preview.File))
	exists, err := pathExists(destination)
	if err != nil {
		return err
	}
	if exists || context.planContext.isPathReserved(destination) {
		addManualCoverReview(context, source, "视频同名封面输出路径已存在或已被本次计划占用；为避免覆盖文件，不生成裁剪动作")
		return nil
	}
	context.planContext.reservePath(destination)
	context.planContext.addItem(destinationrules.PlanItem{
		Source:       source,
		CurrentPath:  source,
		ProposedPath: destination,
		Reason:       "Jellyfin Primary 胜出图已确认是展开封面；裁出前封为视频同名图片，原始胜出图保持不变。",
		Status:       destinationrules.PlanItemStatusProposed,
		Actions: []destinationrules.Action{{
			Type:           destinationrules.ActionTypeImageCrop,
			Title:          "裁出展开封面的前封",
			Details:        "按基线记录的像素矩形裁切；保持源格式并生成独立文件。",
			Source:         source,
			Destination:    destination,
			ImageTransform: cropTransform(preview.CropRectangle),
		}},
	})
	return nil
}

func proposeVideoNamedSleevePlan(context *folderPlanContext, preview PrimaryImagePreview, source string) error {
	extension := filepath.Ext(preview.File)
	extraFanartPath := filepath.Join(context.folderPath, "extrafanart")
	safeDirectory, err := isSafeExtraFanartDirectory(extraFanartPath)
	if err != nil {
		return err
	}
	if !safeDirectory {
		addManualCoverReview(context, source, "extrafanart 路径不是普通目录；为避免越界写入，不生成临时裁剪或归档动作")
		return nil
	}
	temporaryPath, err := nextUnusedPath(extraFanartPath, "Cover.Sleeve-crop", extension, context.planContext)
	if err != nil {
		return err
	}
	archivePath, duplicate, err := sleeveArchivePath(extraFanartPath, extension, preview.SourceSHA256, context.planContext)
	if err != nil {
		return err
	}
	context.planContext.reservePath(temporaryPath)
	context.planContext.reservePath(archivePath)
	finalPath := source
	actions := []destinationrules.Action{{
		Type:           destinationrules.ActionTypeImageCrop,
		Title:          "先生成临时前封图片",
		Details:        "将裁剪结果写入 extrafanart 的唯一临时路径，避免覆盖视频同名 Primary 图片。",
		Source:         source,
		Destination:    temporaryPath,
		ImageTransform: cropTransform(preview.CropRectangle),
	}}
	if duplicate {
		actions = append(actions, destinationrules.Action{
			Type:        destinationrules.ActionTypeDeleteDuplicate,
			Title:       "移除重复的展开封面源图",
			Details:     "仅在调用方再次验证两文件内容完全相同时删除电影根目录中的重复源图。",
			Source:      source,
			Destination: archivePath,
			DuplicateFiles: &destinationrules.DuplicateFiles{
				KeepPath:   archivePath,
				DeletePath: source,
			},
		})
	} else {
		actions = append(actions, destinationrules.Action{
			Type:        destinationrules.ActionTypeMove,
			Title:       "归档展开封面源图",
			Details:     "保留原图到 extrafanart，作为 Backdrop 素材而非 Primary 封面。",
			Source:      source,
			Destination: archivePath,
		})
	}
	actions = append(actions, destinationrules.Action{
		Type:        destinationrules.ActionTypeMove,
		Title:       "将裁剪结果移回电影目录",
		Details:     "从临时路径移回视频同名位置，成为 Jellyfin Primary 封面候选。",
		Source:      temporaryPath,
		Destination: finalPath,
	})
	context.planContext.addItem(destinationrules.PlanItem{
		Source:       source,
		CurrentPath:  source,
		ProposedPath: finalPath,
		Reason:       "Jellyfin Primary 胜出图与视频同名；按顺序先裁剪到临时文件，再归档或去重原图，最后恢复视频同名封面。",
		Status:       destinationrules.PlanItemStatusProposed,
		Actions:      actions,
	})
	return nil
}

func isSafeExtraFanartDirectory(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return info.IsDir() && info.Mode()&os.ModeSymlink == 0, nil
}

func cropTransform(rectangle *CropRectangle) *destinationrules.ImageTransform {
	return &destinationrules.ImageTransform{
		Crop: &destinationrules.ImageCropOptions{
			Mode:   destinationrules.ImageCropModeRectangle,
			X:      rectangle.X,
			Y:      rectangle.Y,
			Width:  rectangle.Width,
			Height: rectangle.Height,
		},
	}
}

func sleeveArchivePath(directory, extension, sourceHash string, plan *planContext) (string, bool, error) {
	for index := 1; index <= maxDirectoryEntries; index++ {
		name := "Cover.Sleeve"
		if index > 1 {
			name += fmt.Sprintf("-%d", index)
		}
		candidate := filepath.Join(directory, name+extension)
		if plan.isPathReserved(candidate) {
			continue
		}
		info, err := os.Lstat(candidate)
		if errors.Is(err, os.ErrNotExist) {
			return candidate, false, nil
		}
		if err != nil {
			return "", false, err
		}
		if info.Mode().IsRegular() && sourceHash != "" {
			hash, err := hashFileSHA256(candidate)
			if err != nil {
				return "", false, err
			}
			if hash == sourceHash {
				return candidate, true, nil
			}
		}
	}
	return "", false, fmt.Errorf("无法为展开封面找到可用的归档路径")
}

func nextUnusedPath(directory, base, extension string, plan *planContext) (string, error) {
	for index := 1; index <= maxDirectoryEntries; index++ {
		name := base
		if index > 1 {
			name += fmt.Sprintf("-%d", index)
		}
		candidate := filepath.Join(directory, name+extension)
		if plan.isPathReserved(candidate) {
			continue
		}
		exists, err := pathExists(candidate)
		if err != nil {
			return "", err
		}
		if !exists {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("无法为展开封面裁剪结果找到唯一临时路径")
}

func pathExists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func maxInt(left, right int) int {
	if left > right {
		return left
	}
	return right
}

func minInt(left, right int) int {
	if left < right {
		return left
	}
	return right
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}
