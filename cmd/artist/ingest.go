package main

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// runIngest transcodes one source file into fMP4 HLS and publishes it.
func runIngest(st *store_, dataDir, ffmpeg string, args []string) error {
	fs := flag.NewFlagSet("ingest", flag.ExitOnError)
	file := fs.String("file", "", "source audio file")
	title := fs.String("title", "", "track title")
	artistName := fs.String("artist", "", "artist name")
	album := fs.String("album", "", "album name")
	id := fs.String("id", "", "track id (defaults to a random one)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *file == "" || *title == "" || *artistName == "" {
		return fmt.Errorf("-file, -title and -artist are required")
	}

	trackID := *id
	if trackID == "" {
		b := make([]byte, 8)
		if _, err := rand.Read(b); err != nil {
			return err
		}
		trackID = hex.EncodeToString(b)
	}

	outDir := filepath.Join(dataDir, "media", trackID)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}

	rawPlaylist := filepath.Join(outDir, "raw.m3u8")
	cmd := exec.Command(ffmpeg,
		"-y", "-i", *file,
		"-vn", "-c:a", "aac", "-b:a", "128k", "-ac", "2",
		"-f", "hls", "-hls_time", "6", "-hls_playlist_type", "vod",
		"-hls_segment_type", "fmp4", "-hls_fmp4_init_filename", "init.mp4",
		"-hls_segment_filename", filepath.Join(outDir, "seg%d.m4s"),
		rawPlaylist,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("ffmpeg: %w\n%s", err, tail(string(out), 8))
	}

	segments, err := parsePlaylist(rawPlaylist)
	if err != nil {
		return err
	}

	var total int64
	for _, s := range segments {
		total += s.DurationMs
	}

	var albumPtr *string
	if *album != "" {
		albumPtr = album
	}

	track := Track{
		ID:         trackID,
		Title:      *title,
		ArtistName: *artistName,
		Album:      albumPtr,
		DurationMs: total,
		MediaPath:  "/media/" + trackID + "/master.m3u8",
		Segments:   segments,
	}
	if err := st.saveTrack(track); err != nil {
		return err
	}

	fmt.Printf("published %s (%s — %s, %d ms, %d segments)\n",
		track.ID, track.Title, track.ArtistName, track.DurationMs, len(track.Segments))
	return nil
}

// parsePlaylist reads the EXTINF durations ffmpeg produced.
func parsePlaylist(path string) ([]Segment, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var segments []Segment
	var pending float64
	hasPending := false

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		switch {
		case strings.HasPrefix(line, "#EXTINF:"):
			value := strings.TrimSuffix(strings.SplitN(line, ":", 2)[1], ",")
			if idx := strings.Index(value, ","); idx >= 0 {
				value = value[:idx]
			}
			secs, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
			if err != nil {
				return nil, fmt.Errorf("bad EXTINF %q: %w", line, err)
			}
			pending = secs
			hasPending = true
		case line == "" || strings.HasPrefix(line, "#"):
			continue
		case hasPending:
			segments = append(segments, Segment{
				Name:       line,
				DurationMs: int64(secsToMs(pending)),
			})
			hasPending = false
		}
	}
	return segments, scanner.Err()
}

func secsToMs(secs float64) float64 { return secs * 1000 }

func tail(s string, lines int) string {
	parts := strings.Split(strings.TrimSpace(s), "\n")
	if len(parts) > lines {
		parts = parts[len(parts)-lines:]
	}
	return strings.Join(parts, "\n")
}
