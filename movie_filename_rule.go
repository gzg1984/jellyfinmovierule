package jellyfinmovie

import (
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	destinationrules "github.com/gzg1984/destination-rule-protocol"
)

type movieNFO struct {
	XMLName xml.Name
	Title   string `xml:"title"`
}

func registerMovieFilenameInspectionRule(registry *ruleRegistry) {
	registry.registerFolderInspectionRule(folderInspectionRule{
		name: "movie-filename-match",
		apply: func(context *folderInspectionContext) {
			if context.hasValidMovieNFO || context.hasNonMovieNFO {
				return
			}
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
}

func registerMovieFilenamePlanRule(registry *ruleRegistry) {
	registry.registerFolderPlanRule(folderPlanRule{
		name:  "movie-filename-mismatch",
		apply: proposeMovieFilenameRepairs,
	})
}

func parseNFO(data []byte) (movieNFO, bool) {
	var nfo movieNFO
	if err := xml.Unmarshal(data, &nfo); err != nil {
		return movieNFO{}, false
	}
	return nfo, true
}

func directoryNFOStatus(directory string) (hasValidMovieNFO, hasNonMovieNFO bool, err error) {
	entries, err := os.ReadDir(directory)
	if errors.Is(err, os.ErrNotExist) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".nfo") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(directory, entry.Name()))
		if err != nil {
			return false, false, err
		}
		nfo, parseable := parseNFO(data)
		if !parseable {
			continue
		}
		if nfo.XMLName.Local == "movie" && strings.TrimSpace(nfo.Title) != "" {
			hasValidMovieNFO = true
		} else if nfo.XMLName.Local != "movie" {
			hasNonMovieNFO = true
		}
	}
	return hasValidMovieNFO, hasNonMovieNFO, nil
}

func proposeMovieFilenameRepairs(context *folderPlanContext) error {
	if context.folder.Status == "unsupported" || context.hasValidMovieNFO || context.hasNonMovieNFO {
		return nil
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
	return nil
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
