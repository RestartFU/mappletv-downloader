package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

var (
	episodePattern = regexp.MustCompile(`^/watch/tv/\d+-\d+-\d+$`)
	seriesPattern  = regexp.MustCompile(`^/(?:watch/)?tv/\d+$`)
)

func main() {
	target := flag.String("url", "", "Target URL")
	flag.Parse()

	if *target == "" {
		log.Fatal("missing -url argument")
	}

	parsed, err := url.Parse(*target)
	if err != nil {
		log.Fatal(err)
	}

	switch {
	case episodePattern.MatchString(parsed.Path):
		fmt.Println(*target)

	case seriesPattern.MatchString(parsed.Path):
		seasons, err := getEpisodes(*target)
		if err != nil {
			log.Fatal(err)
		}

		keys := make([]string, 0, len(seasons))

		for season := range seasons {
			keys = append(keys, season)
		}

		sort.Slice(keys, func(i, j int) bool {
			a, _ := strconv.Atoi(keys[i])
			b, _ := strconv.Atoi(keys[j])
			return a < b
		})

		for seasonNum, season := range keys {
			for episodeNum, episode := range seasons[season] {
				downloadURL, err := get1080p(episode)
				if err != nil {
					log.Printf("couldn't get 1080p HLS url for episode %d, season %d", episodeNum, seasonNum)
					continue
				}
				download(downloadURL, fmt.Sprintf("output/season-%d/episode-%d.mp4", seasonNum, episodeNum), "https://"+parsed.Host)
			}
		}

	default:
		log.Fatal("unsupported URL")
	}
}

func getEpisodes(target string) (map[string][]string, error) {
	opts := append(
		chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", false),
	)

	allocCtx, cancel := chromedp.NewExecAllocator(
		context.Background(), opts...,
	)
	defer cancel()

	ctx, cancel := chromedp.NewContext(allocCtx)
	defer cancel()

	if err := chromedp.Do(ctx,
		chromedp.Navigate(target),
		chromedp.WaitReady("body"),
	); err != nil {
		return nil, err
	}

	return chromedp.Run(ctx,
		chromedp.Evaluate[map[string][]string](
			episodeScript,
			chromedp.EvalAwaitPromise,
		),
	)
}

const episodeScript = `
(async () => {
	const buttons = [...document.querySelectorAll('button')]
		.filter(b => /^season_\d+\.0$/i.test(b.textContent.trim()));

	const result = {};

	for (const button of buttons) {
		const season = Number(button.textContent.match(/\d+/)[0]);

		button.click();

		await new Promise(r => setTimeout(r, 1500));

		result[season] = [...new Set(
			[...document.querySelectorAll('a[href]')]
				.map(a => a.href)
				.filter(u => new RegExp(
					'/watch/tv/\\d+-' + season + '-\\d+$'
				).test(u))
		)].sort((a, b) =>
			Number(a.split('-').at(-1)) -
			Number(b.split('-').at(-1))
		);
	}

	return result;
})()
`

func get1080p(target string) (string, error) {
	opts := append(
		chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", false),
	)

	allocCtx, cancel := chromedp.NewExecAllocator(
		context.Background(), opts...,
	)
	defer cancel()

	ctx, cancel := chromedp.NewContext(allocCtx)
	defer cancel()

	result := make(chan string, 1)

	if err := chromedp.Listen(ctx, func(ev any) {
		e, ok := ev.(*network.EventResponseReceived)
		if !ok {
			return
		}

		if e.Response.Status != 200 ||
			!strings.Contains(e.Response.URL, "1080p.m3u8") {
			return
		}

		select {
		case result <- e.Response.URL:
		default:
		}
	}); err != nil {
		return "", err
	}

	if err := chromedp.Do(ctx,
		chromedp.Navigate(target),
	); err != nil {
		return "", err
	}

	select {
	case streamURL := <-result:
		return streamURL, nil

	case <-time.After(60 * time.Second):
		return "", fmt.Errorf("timed out waiting for 1080p playlist")
	}
}

func download(streamURL, output, origin string) error {
	if err := os.MkdirAll(filepath.Dir(output), 0755); err != nil {
		log.Fatal(err)
	}
	headers := "Accept: */*\r\n" +
		"Accept-Language: en-US,en;q=0.9\r\n"

	args := []string{
		"-hide_banner",
		"-user_agent",
		"Mozilla/5.0 (X11; Linux x86_64; rv:162.0) Gecko/20100101 Firefox/162.0",
	}

	if origin != "" {
		headers += "Origin: " + origin + "\r\n"
		args = append(args, "-referer", origin+"/")
	}

	args = append(args,
		"-headers", headers,
		"-i", streamURL,
		"-c", "copy",
		"-movflags", "+faststart",
		output,
	)

	cmd := exec.Command("ffmpeg", args...)

	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin

	return cmd.Run()
}
