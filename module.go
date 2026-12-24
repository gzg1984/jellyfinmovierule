package jellyfinmovie

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	destinationrules "github.com/gzg1984/destination-rule-protocol"
)

const PackID = "jellyfin-movie-directory"
const PackVersion = "1.0.0"
const maxDirectoryEntries = 10000

var episodeFilename = regexp.MustCompile(`(?i)(^|[ ._-])S[0-9]{1,2}E[0-9]{1,2}([ ._-]|$)|(^|[ ._-])[0-9]{1,2}x[0-9]{1,2}([ ._-]|$)`)

type Module struct{}

type MovieFolderPreview struct {
	RelativePath string   `json:"relative_path"`
	VideoFiles   []string `json:"video_files"`
	Status       string   `json:"status"`
	Issues       []string `json:"issues,omitempty"`
	PosterFile   string   `json:"poster_file,omitempty"`
}

type Baseline struct {
	ObservedAt            string               `json:"observed_at"`
	VideoCount            int                  `json:"video_count"`
	CandidateMovieCount   int                  `json:"candidate_movie_count"`
	RootVideoCount        int                  `json:"root_video_count"`
	RootVideoFiles        []string             `json:"root_video_files"`
	Truncated             bool                 `json:"truncated"`
	MovieFolders          []MovieFolderPreview `json:"movie_folders"`
	ProjectedConsumerView []string             `json:"projected_consumer_view"`
	Interpretation        string               `json:"interpretation"`
}

type folderInspectionContext struct {
	folderName string
	videoFiles []string
	hasNFO     bool
	preview    *MovieFolderPreview
}

type planContext struct {
	root     string
	baseline Baseline
	plan     *destinationrules.Plan
}

type folderPlanContext struct {
	planContext *planContext
	folder      MovieFolderPreview
	folderPath  string
	folderName  string
}

type folderInspectionRule struct {
	name  string
	apply func(*folderInspectionContext)
}

type rootPlanRule struct {
	name  string
	apply func(*planContext)
}

type folderPlanRule struct {
	name  string
	apply func(*folderPlanContext)
}

type posterRule struct {
	name    string
	matches func(stem, folderName string, videoStems map[string]struct{}) bool
}

// ruleRegistry keeps supported extensions and each rule stage in explicit registration order.
type ruleRegistry struct {
	videoExtensions  []string
	posterExtensions []string
	folderInspection []folderInspectionRule
	rootPlan         []rootPlanRule
	folderPlan       []folderPlanRule
	posterSelection  []posterRule
}

func (registry *ruleRegistry) registerVideoExtension(extension string) {
	registry.videoExtensions = append(registry.videoExtensions, extension)
}

func (registry *ruleRegistry) registerPosterExtension(extension string) {
	registry.posterExtensions = append(registry.posterExtensions, extension)
}

func (registry *ruleRegistry) registerFolderInspectionRule(rule folderInspectionRule) {
	registry.folderInspection = append(registry.folderInspection, rule)
}

func (registry *ruleRegistry) registerRootPlanRule(rule rootPlanRule) {
	registry.rootPlan = append(registry.rootPlan, rule)
}

func (registry *ruleRegistry) registerFolderPlanRule(rule folderPlanRule) {
	registry.folderPlan = append(registry.folderPlan, rule)
}

func (registry *ruleRegistry) registerPosterRule(rule posterRule) {
	registry.posterSelection = append(registry.posterSelection, rule)
}

func newRuleRegistry() ruleRegistry {
	var registry ruleRegistry
	for _, extension := range []string{".mp4", ".mov", ".mkv", ".avi", ".webm", ".wmv", ".rmvb", ".rm"} {
		registry.registerVideoExtension(extension)
	}
	for _, extension := range []string{".jpg", ".jpeg", ".png", ".webp"} {
		registry.registerPosterExtension(extension)
	}
	registry.registerFolderInspectionRule(folderInspectionRule{
		name: "movie-filename-match",
		apply: func(context *folderInspectionContext) {
			for _, video := range context.videoFiles {
				stem := strings.TrimSuffix(video, filepath.Ext(video))
				if !movieFilenameMatches(context.folderName, stem) {
					context.preview.Status = "review"
					context.preview.Issues = append(context.preview.Issues,
						fmt.Sprintf("影片文件 %q 未符合目录基名 %q", video, context.folderName))
				}
			}
		},
	})
	registry.registerFolderInspectionRule(folderInspectionRule{
		name: "episode-layout",
		apply: func(context *folderInspectionContext) {
			for _, video := range context.videoFiles {
				stem := strings.TrimSuffix(video, filepath.Ext(video))
				if episodeFilename.MatchString(stem) {
					context.preview.Status = "unsupported"
					context.preview.Issues = append(context.preview.Issues,
						"检测到疑似连续剧集命名；Jellyfin 电影目录适配包不处理季集结构")
					return
				}
			}
		},
	})
	registry.registerFolderInspectionRule(folderInspectionRule{
		name: "nfo-companion",
		apply: func(context *folderInspectionContext) {
			if !context.hasNFO {
				context.preview.Issues = append(context.preview.Issues, "目录中未发现 NFO 伴随文件")
			}
		},
	})
	registry.registerRootPlanRule(rootPlanRule{
		name:  "root-video-files",
		apply: proposeRootVideoMoves,
	})
	registry.registerFolderPlanRule(folderPlanRule{
		name:  "unsupported-episode-files",
		apply: retainUnsupportedEpisodeFiles,
	})
	registry.registerFolderPlanRule(folderPlanRule{
		name:  "movie-filename-mismatch",
		apply: proposeMovieFilenameRepairs,
	})
	registry.registerPosterRule(posterRule{
		name: "poster",
		matches: func(stem, _ string, _ map[string]struct{}) bool {
			return stem == "poster"
		},
	})
	registry.registerPosterRule(posterRule{
		name: "folder",
		matches: func(stem, _ string, _ map[string]struct{}) bool {
			return stem == "folder"
		},
	})
	registry.registerPosterRule(posterRule{
		name: "cover",
		matches: func(stem, _ string, _ map[string]struct{}) bool {
			return stem == "cover"
		},
	})
	registry.registerPosterRule(posterRule{
		name: "movie",
		matches: func(stem, _ string, _ map[string]struct{}) bool {
			return stem == "movie"
		},
	})
	registry.registerPosterRule(posterRule{
		name: "folder-name",
		matches: func(stem, folderName string, _ map[string]struct{}) bool {
			return strings.EqualFold(stem, folderName)
		},
	})
	registry.registerPosterRule(posterRule{
		name: "video-name",
		matches: func(stem, _ string, videoStems map[string]struct{}) bool {
			_, exists := videoStems[stem]
			return exists
		},
	})
	return registry
}

var builtInRules = newRuleRegistry()

func New() destinationrules.Module {
	return Module{}
}

func (Module) Metadata() destinationrules.Metadata {
	return destinationrules.Metadata{
		ID:            PackID,
		Version:       PackVersion,
		Name:          "Jellyfin 电影目录",
		MediaKind:     "movie",
		Consumer:      "Jellyfin 电影库",
		Protocol:      "local",
		LayoutSummary: "通常每部电影使用独立目录，影片文件以目录名为基名；NFO、图片等可作为伴随文件。",
		KnownLimitations: []string{
			"本适配包仅覆盖电影库，不覆盖连续剧、季、集目录。",
			"当前基线是本地结构预演，不是 Jellyfin 服务端扫描结果。",
		},
	}
}

func (Module) InspectDirectory(root string) (json.RawMessage, error) {
	baseline, err := inspectDirectory(root)
	if err != nil {
		return nil, err
	}
	return json.Marshal(baseline)
}

func (Module) BuildPlan(input destinationrules.PlanInput) (destinationrules.Plan, error) {
	root := filepath.Clean(input.Root)
	if !filepath.IsAbs(root) {
		return destinationrules.Plan{}, errors.New("目标绑定路径必须是绝对路径")
	}
	var baseline Baseline
	if err := json.Unmarshal(input.Baseline, &baseline); err != nil {
		return destinationrules.Plan{}, fmt.Errorf("解析 Jellyfin 电影目录基线失败：%w", err)
	}

	plan := destinationrules.Plan{Items: []destinationrules.PlanItem{}}
	context := &planContext{root: root, baseline: baseline, plan: &plan}
	for _, rule := range builtInRules.rootPlan {
		rule.apply(context)
	}
	for _, folder := range baseline.MovieFolders {
		folderPath := filepath.Join(root, filepath.FromSlash(folder.RelativePath))
		folderContext := &folderPlanContext{
			planContext: context,
			folder:      folder,
			folderPath:  folderPath,
			folderName:  filepath.Base(folderPath),
		}
		for _, rule := range builtInRules.folderPlan {
			rule.apply(folderContext)
		}
	}

	if baseline.Truncated {
		plan.Notes = append(plan.Notes, "基线扫描达到上限；本 Plan 只包含已扫描到的项目，不能视为完整目录复核。")
	}
	manualCount := 0
	unsupportedCount := 0
	for _, item := range plan.Items {
		switch item.Status {
		case destinationrules.PlanItemStatusManual:
			manualCount++
		case destinationrules.PlanItemStatusUnsupported:
			unsupportedCount++
		}
	}
	if manualCount > 0 {
		plan.Notes = append(plan.Notes, fmt.Sprintf("%d 个项目无法安全推断修改路径，已保留为人工判断项；不会自动执行。", manualCount))
	}
	if unsupportedCount > 0 {
		plan.Notes = append(plan.Notes, fmt.Sprintf("%d 个项目疑似连续剧集，不属于 Jellyfin 电影适配包，不会生成移动操作。", unsupportedCount))
	}
	return plan, nil
}

func (context *planContext) addItem(item destinationrules.PlanItem) {
	context.plan.Items = append(context.plan.Items, item)
}

func (context *planContext) addMoveItem(source, proposedPath, reason, title string) {
	context.addItem(destinationrules.PlanItem{
		Source:       source,
		CurrentPath:  source,
		ProposedPath: proposedPath,
		Reason:       reason,
		Status:       destinationrules.PlanItemStatusProposed,
		Actions: []destinationrules.Action{{
			Type:        destinationrules.ActionTypeMove,
			Title:       title,
			Details:     reason,
			Source:      source,
			Destination: proposedPath,
		}},
	})
}

func proposeRootVideoMoves(context *planContext) {
	for _, filename := range context.baseline.RootVideoFiles {
		source := filepath.Join(context.root, filename)
		stem := strings.TrimSuffix(filename, filepath.Ext(filename))
		if episodeFilename.MatchString(stem) {
			context.addItem(destinationrules.PlanItem{
				Source:      source,
				CurrentPath: source,
				Reason:      "根目录视频疑似为连续剧集；电影适配包不自动修改。",
				Status:      destinationrules.PlanItemStatusUnsupported,
			})
			continue
		}
		proposedPath := filepath.Join(context.root, stem, filename)
		reason := "根目录视频建议移入以文件名为基名的独立电影目录；请确认该文件确为电影。"
		context.addMoveItem(source, proposedPath, reason, "移入独立电影目录")
	}
}

func retainUnsupportedEpisodeFiles(context *folderPlanContext) {
	if context.folder.Status != "unsupported" {
		return
	}
	for _, filename := range context.folder.VideoFiles {
		source := filepath.Join(context.folderPath, filename)
		context.planContext.addItem(destinationrules.PlanItem{
			Source:      source,
			CurrentPath: source,
			Reason:      "检测到疑似连续剧集命名；电影适配包不自动修改季集结构。",
			Status:      destinationrules.PlanItemStatusUnsupported,
		})
	}
}

func proposeMovieFilenameRepairs(context *folderPlanContext) {
	if context.folder.Status == "unsupported" {
		return
	}
	for _, filename := range context.folder.VideoFiles {
		stem := strings.TrimSuffix(filename, filepath.Ext(filename))
		if movieFilenameMatches(context.folderName, stem) {
			continue
		}
		source := filepath.Join(context.folderPath, filename)
		reason := fmt.Sprintf("影片名与父目录基名不一致；Jellyfin 电影目录约定要求文件名以 %q 为基名。", context.folderName)
		if len(context.folder.VideoFiles) != 1 {
			context.planContext.addItem(destinationrules.PlanItem{
				Source:      source,
				CurrentPath: source,
				Reason:      reason + "同目录包含多个视频，无法安全推断版本命名，需人工判断。",
				Status:      destinationrules.PlanItemStatusManual,
			})
			continue
		}
		proposedPath := filepath.Join(context.folderPath, context.folderName+filepath.Ext(filename))
		context.planContext.addMoveItem(source, proposedPath, reason, "修正影片文件名")
	}
}

func (Module) FindPosterFile(moviePath, relativePath string, rawBaseline json.RawMessage) (string, error) {
	cleanRelativePath := filepath.Clean(filepath.FromSlash(relativePath))
	if filepath.IsAbs(cleanRelativePath) || cleanRelativePath == "." || cleanRelativePath == ".." ||
		strings.HasPrefix(cleanRelativePath, ".."+string(filepath.Separator)) {
		return "", destinationrules.ErrNotFound
	}
	var baseline Baseline
	if err := json.Unmarshal(rawBaseline, &baseline); err != nil {
		return "", fmt.Errorf("解析 Jellyfin 电影目录基线失败：%w", err)
	}
	normalizedRelativePath := filepath.ToSlash(cleanRelativePath)
	var folder *MovieFolderPreview
	for i := range baseline.MovieFolders {
		if baseline.MovieFolders[i].RelativePath == normalizedRelativePath {
			folder = &baseline.MovieFolders[i]
			break
		}
	}
	if folder == nil {
		return "", destinationrules.ErrNotFound
	}
	return findPosterFile(moviePath, *folder)
}

func inspectDirectory(root string) (Baseline, error) {
	type directoryContents struct {
		videoFiles  []string
		posterFiles []string
		hasNFO      bool
	}
	contents := make(map[string]*directoryContents)
	baseline := Baseline{
		ObservedAt:            time.Now().UTC().Format(time.RFC3339),
		MovieFolders:          []MovieFolderPreview{},
		ProjectedConsumerView: []string{},
		Interpretation:        "这是基于目录名和视频文件名的本地契约预演，不是 Jellyfin 服务端扫描结果；媒体库类型、元数据提供方和服务端版本可能影响最终识别。",
	}
	entryCount := 0
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		entryCount++
		if entryCount > maxDirectoryEntries {
			baseline.Truncated = true
			return fs.SkipAll
		}
		if entry.IsDir() {
			contents[filepath.Clean(path)] = &directoryContents{}
			return nil
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if strings.EqualFold(filepath.Ext(entry.Name()), ".nfo") {
			parent := filepath.Dir(path)
			if contents[parent] == nil {
				contents[parent] = &directoryContents{}
			}
			contents[parent].hasNFO = true
			return nil
		}
		if isSupportedPosterImage(entry.Name()) {
			parent := filepath.Dir(path)
			if contents[parent] == nil {
				contents[parent] = &directoryContents{}
			}
			contents[parent].posterFiles = append(contents[parent].posterFiles, entry.Name())
			return nil
		}
		if !isVideoFile(entry.Name()) {
			return nil
		}
		parent := filepath.Dir(path)
		if contents[parent] == nil {
			contents[parent] = &directoryContents{}
		}
		contents[parent].videoFiles = append(contents[parent].videoFiles, entry.Name())
		baseline.VideoCount++
		return nil
	})
	if err != nil {
		return Baseline{}, err
	}

	root = filepath.Clean(root)
	rootContents := contents[root]
	if rootContents == nil {
		rootContents = &directoryContents{}
	}
	rootVideos := rootContents.videoFiles
	sort.Strings(rootVideos)
	baseline.RootVideoCount = len(rootVideos)
	baseline.RootVideoFiles = append([]string(nil), rootVideos...)
	if len(rootVideos) > 0 {
		baseline.ProjectedConsumerView = append(baseline.ProjectedConsumerView, "根目录视频文件（建议整理进各自的电影目录）")
	}
	directories := make([]string, 0, len(contents))
	for directory, content := range contents {
		if directory != root && len(content.videoFiles) > 0 {
			directories = append(directories, directory)
		}
	}
	sort.Strings(directories)
	candidateCount := 0
	for _, directory := range directories {
		content := contents[directory]
		relative, err := filepath.Rel(root, directory)
		if err != nil {
			return Baseline{}, fmt.Errorf("计算电影目录相对路径失败：%w", err)
		}
		folderName := filepath.Base(directory)
		preview := MovieFolderPreview{
			RelativePath: filepath.ToSlash(relative),
			VideoFiles:   append([]string(nil), content.videoFiles...),
			Status:       "candidate",
			Issues:       []string{},
		}
		sort.Strings(preview.VideoFiles)
		preview.PosterFile = selectPosterFile(folderName, preview.VideoFiles, content.posterFiles)
		context := &folderInspectionContext{
			folderName: folderName,
			videoFiles: preview.VideoFiles,
			hasNFO:     content.hasNFO,
			preview:    &preview,
		}
		for _, rule := range builtInRules.folderInspection {
			rule.apply(context)
		}
		if preview.Status == "candidate" {
			candidateCount++
		}
		baseline.MovieFolders = append(baseline.MovieFolders, preview)
		baseline.ProjectedConsumerView = append(baseline.ProjectedConsumerView, preview.RelativePath)
	}
	baseline.CandidateMovieCount = candidateCount
	if baseline.Truncated {
		baseline.ProjectedConsumerView = append(baseline.ProjectedConsumerView, "扫描达到上限，结果不完整")
	}
	return baseline, nil
}

func isVideoFile(filename string) bool {
	return hasRegisteredExtension(filepath.Ext(filename), builtInRules.videoExtensions)
}

func hasRegisteredExtension(extension string, registered []string) bool {
	for _, candidate := range registered {
		if strings.EqualFold(extension, candidate) {
			return true
		}
	}
	return false
}

func isSupportedPosterImage(filename string) bool {
	return hasRegisteredExtension(filepath.Ext(filename), builtInRules.posterExtensions)
}

func selectPosterFile(folderName string, videoFiles, imageFiles []string) string {
	if len(imageFiles) == 0 {
		return ""
	}
	sort.Strings(imageFiles)
	bestName := ""
	bestPriority := len(builtInRules.posterSelection)
	videoStems := make(map[string]struct{}, len(videoFiles))
	for _, video := range videoFiles {
		videoStems[strings.ToLower(strings.TrimSuffix(video, filepath.Ext(video)))] = struct{}{}
	}
	for _, image := range imageFiles {
		stem := strings.ToLower(strings.TrimSuffix(image, filepath.Ext(image)))
		for priority, rule := range builtInRules.posterSelection {
			if rule.matches(stem, folderName, videoStems) {
				if priority < bestPriority {
					bestPriority = priority
					bestName = image
				}
				break
			}
		}
	}
	return bestName
}

func findPosterFile(moviePath string, folder MovieFolderPreview) (string, error) {
	if folder.PosterFile != "" && filepath.Base(folder.PosterFile) == folder.PosterFile &&
		isSupportedPosterImage(folder.PosterFile) {
		info, err := os.Lstat(filepath.Join(moviePath, folder.PosterFile))
		if err == nil && info.Mode().IsRegular() {
			return folder.PosterFile, nil
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}

	entries, err := os.ReadDir(moviePath)
	if err != nil {
		return "", err
	}
	imageFiles := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 ||
			!isSupportedPosterImage(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return "", err
		}
		if info.Mode().IsRegular() {
			imageFiles = append(imageFiles, entry.Name())
		}
	}
	return selectPosterFile(filepath.Base(moviePath), folder.VideoFiles, imageFiles), nil
}

func movieFilenameMatches(folderName, videoStem string) bool {
	if videoStem == folderName {
		return true
	}
	if !strings.HasPrefix(videoStem, folderName) {
		return false
	}
	suffix := strings.TrimLeft(videoStem[len(folderName):], " ")
	if suffix == "" {
		return false
	}
	return strings.ContainsRune("-._[", rune(suffix[0]))
}
