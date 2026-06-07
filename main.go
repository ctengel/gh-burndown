package main

import (
	"context"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/google/go-github/v62/github"
	"golang.org/x/oauth2"
)

type IssueEntry struct {
	Number         int
	CreatedAt      time.Time
	ClosedAt       *time.Time
	MilestonedAt   time.Time
	DemilestonedAt *time.Time
}

type MilestoneInfo struct {
	Owner, Repo string
	Number      int
	Title       string
	DueOn       *time.Time
	CreatedAt   time.Time
}

type DayPoint struct {
	Date  time.Time
	Count int
}

func parseMilestoneURL(rawURL string) (owner, repo string, number int, err error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", "", 0, fmt.Errorf("invalid URL: %w", err)
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 4 || parts[2] != "milestone" {
		return "", "", 0, fmt.Errorf("expected https://github.com/owner/repo/milestone/N, got: %s", rawURL)
	}
	n, err := strconv.Atoi(parts[3])
	if err != nil {
		return "", "", 0, fmt.Errorf("milestone number must be an integer: %s", parts[3])
	}
	return parts[0], parts[1], n, nil
}

func resolveToken() (string, error) {
	if t := os.Getenv("GITHUB_TOKEN"); t != "" {
		return t, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "gh", "auth", "token").Output()
	if err == nil {
		t := strings.TrimSpace(string(out))
		if t != "" {
			return t, nil
		}
	}
	return "", fmt.Errorf("no GitHub token found: set GITHUB_TOKEN env var or run 'gh auth login'")
}

func newGitHubClient(ctx context.Context, token string) *github.Client {
	ts := oauth2.StaticTokenSource(&oauth2.Token{AccessToken: token})
	tc := oauth2.NewClient(ctx, ts)
	return github.NewClient(tc)
}

func fetchMilestone(ctx context.Context, client *github.Client, owner, repo string, number int) (*MilestoneInfo, error) {
	m, _, err := client.Issues.GetMilestone(ctx, owner, repo, number)
	if err != nil {
		return nil, fmt.Errorf("fetching milestone: %w", err)
	}
	info := &MilestoneInfo{
		Owner:     owner,
		Repo:      repo,
		Number:    number,
		Title:     m.GetTitle(),
		CreatedAt: m.GetCreatedAt().Time,
	}
	if due := m.GetDueOn(); !due.IsZero() {
		t := due.Time
		info.DueOn = &t
	}
	return info, nil
}

func fetchAllIssues(ctx context.Context, client *github.Client, owner, repo string, milestoneNumber int) ([]*github.Issue, error) {
	var all []*github.Issue
	opts := &github.IssueListByRepoOptions{
		Milestone: strconv.Itoa(milestoneNumber),
		State:     "all",
		ListOptions: github.ListOptions{PerPage: 100},
	}
	for {
		issues, resp, err := client.Issues.ListByRepo(ctx, owner, repo, opts)
		if err != nil {
			return nil, fmt.Errorf("listing issues: %w", err)
		}
		for _, issue := range issues {
			if issue.IsPullRequest() {
				continue
			}
			all = append(all, issue)
		}
		if resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}
	return all, nil
}

func fetchTimeline(ctx context.Context, client *github.Client, owner, repo string, issueNumber int) ([]*github.Timeline, error) {
	var all []*github.Timeline
	opts := &github.ListOptions{PerPage: 100}
	for {
		events, resp, err := client.Issues.ListIssueTimeline(ctx, owner, repo, issueNumber, opts)
		if err != nil {
			return nil, fmt.Errorf("fetching timeline for issue #%d: %w", issueNumber, err)
		}
		all = append(all, events...)
		if resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}
	return all, nil
}

func buildIssueEntry(issue *github.Issue, events []*github.Timeline, targetMilestoneTitle string) IssueEntry {
	entry := IssueEntry{
		Number:    issue.GetNumber(),
		CreatedAt: issue.GetCreatedAt().Time,
	}
	if ca := issue.GetClosedAt(); !ca.IsZero() {
		t := truncateDay(ca.Time)
		entry.ClosedAt = &t
	}

	var milestonedAt *time.Time
	var demilestonedAt *time.Time

	for _, ev := range events {
		evType := ev.GetEvent()
		// GitHub timeline API only returns milestone title, not number
		if ev.GetMilestone().GetTitle() != targetMilestoneTitle {
			continue
		}
		t := truncateDay(ev.GetCreatedAt().Time)
		switch evType {
		case "milestoned":
			milestonedAt = &t
			demilestonedAt = nil
		case "demilestoned":
			demilestonedAt = &t
		}
	}

	if milestonedAt != nil {
		entry.MilestonedAt = *milestonedAt
	} else {
		entry.MilestonedAt = truncateDay(entry.CreatedAt)
	}
	if demilestonedAt != nil {
		entry.DemilestonedAt = demilestonedAt
	}
	return entry
}

func buildBurndown(entries []IssueEntry, start, end time.Time) []DayPoint {
	var points []DayPoint
	for d := start; !d.After(end); d = d.Add(24 * time.Hour) {
		count := 0
		for _, e := range entries {
			inMilestone := !e.MilestonedAt.After(d) &&
				(e.DemilestonedAt == nil || e.DemilestonedAt.After(d))
			isOpen := e.ClosedAt == nil || e.ClosedAt.After(d)
			if inMilestone && isOpen {
				count++
			}
		}
		points = append(points, DayPoint{d, count})
	}
	return points
}

func idealLine(initialCount, numDays int) []float64 {
	line := make([]float64, numDays+1)
	for i := range line {
		if numDays == 0 {
			line[i] = 0
			continue
		}
		line[i] = float64(initialCount) * float64(numDays-i) / float64(numDays)
	}
	return line
}

func truncateDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func main() {
	startFlag := flag.String("start", "", "chart start date (YYYY-MM-DD); defaults to earliest milestone activity")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: gh-burndown [--start YYYY-MM-DD] <milestone-url>\n")
		fmt.Fprintf(os.Stderr, "Example: gh-burndown https://github.com/owner/repo/milestone/1\n")
		fmt.Fprintf(os.Stderr, "         gh-burndown --start 2024-01-01 https://github.com/owner/repo/milestone/1\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(1)
	}

	owner, repo, milestoneNumber, err := parseMilestoneURL(flag.Arg(0))
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	token, err := resolveToken()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	ctx := context.Background()
	client := newGitHubClient(ctx, token)

	fmt.Fprintf(os.Stderr, "Fetching milestone...\n")
	milestoneInfo, err := fetchMilestone(ctx, client, owner, repo, milestoneNumber)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	fmt.Fprintf(os.Stderr, "Fetching issues...\n")
	rawIssues, err := fetchAllIssues(ctx, client, owner, repo, milestoneNumber)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	if len(rawIssues) == 0 {
		fmt.Printf("Milestone %q (%s/%s #%d) has no issues.\n", milestoneInfo.Title, owner, repo, milestoneNumber)
		os.Exit(0)
	}

	entries := make([]IssueEntry, 0, len(rawIssues))
	for i, issue := range rawIssues {
		fmt.Fprintf(os.Stderr, "Fetching timeline %d/%d...\r", i+1, len(rawIssues))
		events, err := fetchTimeline(ctx, client, owner, repo, issue.GetNumber())
		if err != nil {
			fmt.Fprintf(os.Stderr, "\nWarning: %v\n", err)
		}
		entries = append(entries, buildIssueEntry(issue, events, milestoneInfo.Title))
	}
	fmt.Fprintf(os.Stderr, "\n")

	// Determine chart date range
	start := truncateDay(milestoneInfo.CreatedAt)
	for _, e := range entries {
		t := truncateDay(e.MilestonedAt)
		start = minTime(start, t)
	}

	var end time.Time
	if milestoneInfo.DueOn != nil {
		end = truncateDay(*milestoneInfo.DueOn)
	} else {
		end = truncateDay(time.Now().UTC())
	}

	if *startFlag != "" {
		t, err := time.Parse("2006-01-02", *startFlag)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: invalid --start date %q, expected YYYY-MM-DD\n", *startFlag)
			os.Exit(1)
		}
		start = t.UTC()
	}

	if end.Before(start) {
		end = start
	}

	points := buildBurndown(entries, start, end)
	numDays := len(points) - 1
	ideal := idealLine(points[0].Count, numDays)

	renderChart(milestoneInfo, points, ideal)
}
