package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	"golang.org/x/term"
)

const (
	yLabelWidth = 4
	axisGap     = 2 // "┤ "
	leftMargin  = yLabelWidth + axisGap
	numRows     = 20
)

func terminalWidth() int {
	w, _, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil || w < 40 {
		return 80
	}
	return w
}

func renderChart(info *MilestoneInfo, points []DayPoint, ideal []float64) {
	// Header
	dueStr := "No due date"
	if info.DueOn != nil {
		dueStr = info.DueOn.Format("2006-01-02")
	}
	fmt.Printf("Milestone: %s (%s/%s #%d)\n", info.Title, info.Owner, info.Repo, info.Number)
	numDays := len(points) - 1
	totalIssues := points[0].Count
	fmt.Printf("Start: %s | Due: %s | %d days | %d issues\n\n",
		points[0].Date.Format("2006-01-02"), dueStr, numDays, totalIssues)

	if totalIssues == 0 {
		fmt.Println("No open issues at start of milestone period.")
		return
	}

	today := truncateDay(time.Now().UTC())
	todayIdx := -1
	for i, p := range points {
		if p.Date.Equal(today) {
			todayIdx = i
			break
		}
	}

	chartWidth := terminalWidth() - leftMargin
	if chartWidth < 2 {
		chartWidth = 2
	}

	maxCount := 0
	for _, p := range points {
		if p.Count > maxCount {
			maxCount = p.Count
		}
	}
	if maxCount == 0 {
		fmt.Println("All issues closed or removed from milestone.")
		return
	}

	// Choose Y step for axis labels
	yStep := chooseStep(maxCount, numRows)

	// Build grid [row][col] of runes
	rows := numRows
	grid := make([][]rune, rows)
	for r := range grid {
		grid[r] = make([]rune, chartWidth)
		for c := range grid[r] {
			grid[r][c] = ' '
		}
	}

	// Map day index → column
	colOf := func(i int) int {
		if numDays == 0 {
			return 0
		}
		col := i * (chartWidth - 1) / numDays
		if col >= chartWidth {
			col = chartWidth - 1
		}
		return col
	}

	// Map count → row (row 0 = top = maxCount)
	rowOf := func(count float64) int {
		r := int((float64(maxCount)-count) * float64(rows-1) / float64(maxCount))
		if r < 0 {
			r = 0
		}
		if r >= rows {
			r = rows - 1
		}
		return r
	}

	// Plot ideal line first (lower priority)
	for i, v := range ideal {
		col := colOf(i)
		row := rowOf(v)
		if grid[row][col] == ' ' {
			grid[row][col] = '.'
		}
	}

	// Plot actual burndown (higher priority), stopping at today
	for i, p := range points {
		if p.Date.After(today) {
			break
		}
		col := colOf(i)
		row := rowOf(float64(p.Count))
		grid[row][col] = '*'
	}

	// Draw today's vertical marker
	if todayIdx >= 0 {
		todayCol := colOf(todayIdx)
		for r := 0; r < rows; r++ {
			if grid[r][todayCol] == ' ' {
				grid[r][todayCol] = '│'
			}
		}
	}

	// Print rows
	for r := 0; r < rows; r++ {
		// Determine Y value at this row
		yVal := maxCount - r*(maxCount)/(rows-1)
		if r == rows-1 {
			yVal = 0
		}
		if yVal%yStep == 0 {
			fmt.Printf("%*d ┤ %s\n", yLabelWidth-1, yVal, string(grid[r]))
		} else {
			fmt.Printf("%*s ┤ %s\n", yLabelWidth-1, "", string(grid[r]))
		}
	}

	// Bottom axis with today marker
	axis := []rune(strings.Repeat("─", chartWidth+1))
	if todayIdx >= 0 {
		tc := colOf(todayIdx) + 1 // +1 for the gap after └
		if tc < len(axis) {
			axis[tc] = '┬'
		}
	}
	fmt.Printf("%*s └%s\n", yLabelWidth-1, "", string(axis))

	// Date tick labels
	printDateLabels(points, chartWidth, numDays, todayIdx)

	fmt.Println()
	fmt.Println("  * = actual   . = ideal   │ = today")
}

func printDateLabels(points []DayPoint, chartWidth, numDays, todayIdx int) {
	if numDays == 0 {
		fmt.Printf("%*s  %s\n", leftMargin, "", points[0].Date.Format("Jan 2"))
		return
	}

	// Choose tick interval (days) so labels don't overlap (~7 chars each)
	labelWidth := 7
	intervals := []int{1, 2, 7, 14, 30, 60, 90}
	tickEvery := intervals[len(intervals)-1]
	for _, iv := range intervals {
		colsPerTick := iv * (chartWidth - 1) / numDays
		if colsPerTick >= labelWidth {
			tickEvery = iv
			break
		}
	}

	row := make([]byte, chartWidth+leftMargin+2)
	for i := range row {
		row[i] = ' '
	}

	writeLabel := func(i int) {
		col := leftMargin + 1 + i*(chartWidth-1)/numDays
		label := points[i].Date.Format("Jan 2")
		start := col - len(label)/2
		if start < leftMargin+1 {
			start = leftMargin + 1
		}
		if start+len(label) > len(row) {
			start = len(row) - len(label)
		}
		if start < 0 {
			return
		}
		for j, ch := range []byte(label) {
			if start+j < len(row) {
				row[start+j] = ch
			}
		}
	}

	for i := range points {
		if i%tickEvery == 0 || i == numDays {
			writeLabel(i)
		}
	}
	// Always label today, overwriting interval ticks if needed
	if todayIdx >= 0 {
		writeLabel(todayIdx)
	}

	fmt.Printf("%s\n", strings.TrimRight(string(row), " "))
}

func chooseStep(maxVal, maxRows int) int {
	steps := []int{1, 2, 5, 10, 20, 25, 50, 100, 200, 500}
	for _, s := range steps {
		if maxVal/s <= maxRows {
			return s
		}
	}
	return steps[len(steps)-1]
}

