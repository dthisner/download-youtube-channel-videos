package getYTData

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"regexp"
	"strings"

	"download-youtube/models"
)

type YouTubeChannel struct {
	JsonFilePath        string
	EnvVar              models.EnvVar
	CurrentVideoData    []models.Video
	DownloadedVideoData []models.Video
	UpdateOnly          bool
}

type YouTubeVideoResponse struct {
	Items []struct {
		ID      string `json:"id"`
		Snippet struct {
			Title        string               `json:"title"`
			Description  string               `json:"description"`
			PublishedAt  string               `json:"publishedAt"`
			ChannelTitle string               `json:"channelTitle"`
			Thumbnails   map[string]Thumbnail `json:"thumbnails"`
		} `json:"snippet"`
		ContentDetails struct {
			Duration string `json:"duration"`
		} `json:"contentDetails"`
	} `json:"items"`
}

// get gets all video data based on the channel ID. Will loop until it has recieved all of them or reached the maxResult

func (YT YouTubeChannel) GetData() ([]models.Video, error) {
	var extractedInfo []models.Video
	var existingVideos []models.Video

	// Read existing JSON
	jsonByte, err := os.ReadFile(YT.JsonFilePath)

	if err == nil {
		log.Print("Reading existing JSON file")

		if err := json.Unmarshal(jsonByte, &existingVideos); err != nil {
			return nil, fmt.Errorf("error parsing JSON: %w", err)
		}

	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("error reading JSON: %w", err)
	} else {
		log.Print("No existing JSON file found. Creating a new one.")
	}

	// Retrieve videos from YouTube
	if YT.UpdateOnly {
		log.Print("Update-only mode: skipping YouTube playlist/channel fetch")
	} else if YT.EnvVar.ChannelID != "" {
		newVideoData, err := YT.GetSearchResultVideos()
		if err != nil {
			return nil, err
		}
		extractedInfo = YT.ExtractSearchResultInfo(newVideoData)

	} else if YT.EnvVar.PlaylistID != "" {
		newVideoData, err := YT.GetPlaylistSearchResultVideos()
		if err != nil {
			return nil, err
		}
		extractedInfo = YT.ExtractPlaylistSearchResultInfo(newVideoData)

	} else {
		return nil, fmt.Errorf("neither ChannelID nor PlaylistID has a value")
	}

	existingVideos = UpdateVideoList(existingVideos, extractedInfo)

	// Find videos with missing information
	videoIDs := GetVideosNeedingUpdate(existingVideos)

	// Retrieve missing information
	if len(videoIDs) > 0 {

		log.Printf("Found %d videos needing additional information", len(videoIDs))

		updatedVideos, err := YT.GetVideoDetails(videoIDs)
		if err != nil {
			return nil, fmt.Errorf("error retrieving video details: %w", err)
		}

		existingVideos = UpdateVideoList(existingVideos, updatedVideos)

	} else {
		log.Print("All videos already have complete information")
	}

	// Save updated JSON
	marshalled, err := json.MarshalIndent(existingVideos, "", "    ")
	if err != nil {
		return nil, fmt.Errorf("problem marshalling JSON: %w", err)
	}

	if err := os.WriteFile(YT.JsonFilePath, marshalled, 0644); err != nil {
		return nil, fmt.Errorf("problem writing JSON: %w", err)
	}

	log.Printf("Successfully saved JSON file to: %s", YT.JsonFilePath)

	return existingVideos, nil
}

const (
	baseURL           = "https://www.googleapis.com/youtube/v3"
	searchEndpoint    = "search"
	playlistEndpoint  = "playlistItems"
	defaultPart       = "snippet,id"
	defaultOrder      = "date"
	defaultMaxResults = 50
)

func (YT YouTubeChannel) GetVideoDetails(videoIDs []string) ([]models.Video, error) {

	if len(videoIDs) == 0 {
		return nil, nil
	}

	var videos []models.Video

	// YouTube allows up to 50 IDs per request
	for start := 0; start < len(videoIDs); start += 50 {

		end := start + 50
		if end > len(videoIDs) {
			end = len(videoIDs)
		}

		ids := strings.Join(videoIDs[start:end], ",")

		url := fmt.Sprintf(
			"%s/videos?part=snippet,contentDetails&id=%s&key=%s",
			baseURL,
			ids,
			YT.EnvVar.ApiKey,
		)

		resp, err := http.Get(url)
		if err != nil {
			return nil, err
		}

		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, fmt.Errorf("YouTube API returned status: %s", resp.Status)
		}

		var response YouTubeVideoResponse

		err = json.NewDecoder(resp.Body).Decode(&response)
		resp.Body.Close()

		if err != nil {
			return nil, err
		}

		for _, item := range response.Items {

			video := models.Video{
				ID:           item.ID,
				Title:        item.Snippet.Title,
				Description:  item.Snippet.Description,
				URL:          fmt.Sprintf("https://www.youtube.com/watch?v=%s", item.ID),
				PublishedAt:  item.Snippet.PublishedAt,
				ChannelTitle: item.Snippet.ChannelTitle,
				ThumbnailURL: getThumbUrl(item.Snippet.Thumbnails),
			}

			videos = append(videos, video)
		}
	}

	return videos, nil
}

// buildYouTubeURL constructs the API URL for either search or playlistItems endpoint.
func (YT YouTubeChannel) buildURL(pageToken string) (string, error) {
	var endpoint, idParam, idValue string
	if YT.EnvVar.ChannelID != "" {
		endpoint = searchEndpoint
		idParam = "channelId"
		idValue = YT.EnvVar.ChannelID
	} else {
		endpoint = playlistEndpoint
		idParam = "playlistId"
		idValue = YT.EnvVar.PlaylistID
	}

	return fmt.Sprintf("%s/%s?key=%s&%s=%s&part=%s&order=%s&maxResults=%d&pageToken=%s",
		baseURL, endpoint, YT.EnvVar.ApiKey, idParam, idValue, defaultPart, defaultOrder, defaultMaxResults, pageToken), nil
}

// normalizeTitle standardizes titles for consistent comparison
func normalizeTitle(title string) string {
	return strings.TrimSpace(strings.ToLower(title))
}

func GetVideosNeedingUpdate(videos []models.Video) []string {
	var videoIDs []string

	for _, video := range videos {

		// Check whether any important information is missing
		if video.Title == "" ||
			video.Description == "" ||
			video.ThumbnailURL == "" ||
			video.PublishedAt == "" ||
			video.ChannelTitle == "" {

			videoIDs = append(videoIDs, video.ID)

			log.Printf("Missing information for: %s (%s)",
				video.Title, video.ID)
		}
	}

	return videoIDs
}

// UpdateVideoList matches videos using their YouTube ID.
// Existing videos are updated, and new videos are appended.
func UpdateVideoList(existing, newVideos []models.Video) []models.Video {

	// Build a map of existing video IDs
	videoMap := make(map[string]int)

	for i, video := range existing {
		videoMap[video.ID] = i
	}

	// Process newly fetched videos
	for _, video := range newVideos {

		if index, exists := videoMap[video.ID]; exists {

			// Update existing video
			existing[index] = MergeVideoData(existing[index], video)

			log.Printf("Updated existing video: %s", video.Title)

		} else {

			// Add genuinely new video
			existing = append(existing, video)
			videoMap[video.ID] = len(existing) - 1

			log.Printf("Added new video: %s", video.Title)
		}
	}

	return existing
}

func MergeVideoData(existing, fetched models.Video) models.Video {
	if existing.Title == "" {
		existing.Title = fetched.Title
	}

	if existing.Description == "" {
		existing.Description = fetched.Description
	}

	if existing.URL == "" {
		existing.URL = fetched.URL
	}

	if existing.ThumbnailURL == "" {
		existing.ThumbnailURL = fetched.ThumbnailURL
	}

	if existing.PublishedAt == "" {
		existing.PublishedAt = fetched.PublishedAt
	}

	if existing.ChannelTitle == "" {
		existing.ChannelTitle = fetched.ChannelTitle
	}

	return existing
}

// normalizeTitle normalizes special characters in the title
func normalizeYouTubeTitle(input string) string {
	// Replace & with "and"
	input = strings.ReplaceAll(input, "&", "and")
	input = strings.ReplaceAll(input, " l ", "|")

	return input
}

func extractEpisodeInfo(input string) (string, string, string, error) {
	log.Print("Input: ", input)
	normalizedInput := normalizeYouTubeTitle(input)

	log.Print("normalizedInput: ", normalizedInput)
	// Define the regex pattern to match the title, episode, and season (case-insensitive for EPISODE and Season)
	// Assumes format: "Title | ... EPISODE <number> | Season <number>"
	pattern := `^(.*?)\s*\|\s*.*[Ee][Pp][Ii][Ss][Oo][Dd][Ee]\s+(\d+)\s*\|\s*[Ss][Ee][Aa][Ss][Oo][Nn]\s+(\d+)`
	re := regexp.MustCompile(pattern)

	// Find matches
	matches := re.FindStringSubmatch(normalizedInput)
	if len(matches) != 4 {
		return "", "", "", fmt.Errorf("invalid format: %s", input)
	}

	title := strings.TrimSpace(matches[1])
	episodeStr := matches[2]
	seasonStr := matches[3]

	// Add leading zero to season and episode if needed
	season := seasonStr
	if len(seasonStr) == 1 {
		season = "0" + seasonStr
	}
	episode := episodeStr
	if len(episodeStr) == 1 {
		episode = "0" + episodeStr
	}

	return title, season, episode, nil
}

// getThumbUrl looks for the biggest thumbnail and saves that as the best option for Thumbnail URL
func getThumbUrl(thumbnails map[string]Thumbnail) string {
	var biggestSize = 0
	var thumbnailURL string
	for _, thumb := range thumbnails {
		if thumb.Height > biggestSize {
			biggestSize = thumb.Height
			thumbnailURL = thumb.URL
			log.Printf("biggestSize is now: %d with URL: %s", biggestSize, thumbnailURL)
		}
	}
	return thumbnailURL
}

// printData Just prints some of the selected values
func printData(video models.Video) {
	log.Print("Title ", video.Title)
	log.Print("URL: ", video.URL)
	log.Print("Published At: ", video.PublishedAt)
	log.Print("Channel Title: ", video.ChannelTitle)
	log.Print("Video Thumnail URL: ", video.ThumbnailURL)
	log.Print()
}

func (YT YouTubeChannel) FilePathAndName(video models.Video) models.Video {
	video.Filepath = fmt.Sprintf("%s%s/Season %s/S%sE%s - %s",
		YT.EnvVar.SaveLoc, YT.EnvVar.ChannelName, video.Season, video.Season, video.Episode, video.Title)

	video.Filename = fmt.Sprintf("S%sE%s - %s",
		video.Season, video.Episode, video.Title)

	return video
}
