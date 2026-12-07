package bot

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"

	"github.com/angch/gogcbot/pkg/db"
)

var (
	colBg      = color.RGBA{15, 23, 42, 255}    // #0F172A
	colCard    = color.RGBA{30, 41, 59, 255}    // #1E293B
	colBorder  = color.RGBA{51, 65, 85, 255}    // #334155
	colGrid    = color.RGBA{41, 53, 72, 255}    // #293548
	colText    = color.RGBA{241, 245, 249, 255} // #F1F5F9
	colMuted   = color.RGBA{148, 163, 184, 255} // #94A3B8
	colJoins   = color.RGBA{56, 189, 248, 255}  // #38BDF8
	colBans    = color.RGBA{248, 113, 113, 255} // #F87171
	colFlags   = color.RGBA{251, 191, 36, 255}  // #FBBF24
	colPending = color.RGBA{167, 139, 250, 255} // #A78BFA
	colGreen   = color.RGBA{52, 211, 153, 255}  // #34D399
)

// RenderStats7DImage renders a minimal dark-mode 800x440 PNG summary card
// for 7-day moderation statistics using pure Go standard library imaging.
func RenderStats7DImage(stats *db.ModerationStats7D) ([]byte, error) {
	if stats == nil {
		return nil, fmt.Errorf("stats cannot be nil")
	}

	const W, H = 800, 440
	img := image.NewRGBA(image.Rect(0, 0, W, H))
	draw.Draw(img, img.Bounds(), &image.Uniform{colBg}, image.Point{}, draw.Src)

	// Header
	drawText(img, 20, 18, 2, "GOGCBOT // 7D MODERATION", colText)
	dateRange := fmt.Sprintf("%s .. %s", stats.StartDate, stats.EndDate)
	drawText(img, W-20-textWidth(dateRange, 2), 18, 2, dateRange, colMuted)

	// 4 KPI Cards
	kpis := []struct {
		label string
		val   int
		col   color.RGBA
	}{
		{"JOINS", stats.TotalJoins, colJoins},
		{"BANS", stats.TotalBans, colBans},
		{"FLAGS", stats.TotalFlags, colFlags},
		{"PENDING", stats.PendingFlags, colPending},
	}
	cardW := 180
	gap := 13
	startX := 20
	for i, k := range kpis {
		x := startX + i*(cardW+gap)
		drawCard(img, x, 48, cardW, 74, colCard, colBorder)
		fillRect(img, x, 48, cardW, 3, k.col)
		drawText(img, x+12, 60, 2, k.label, colMuted)
		drawText(img, x+12, 84, 3, fmt.Sprintf("%d", k.val), k.col)
	}

	// 7-Day Grouped Bar Chart Panel
	const chartX, chartY, chartW, chartH = 20, 134, 760, 182
	drawCard(img, chartX, chartY, chartW, chartH, colCard, colBorder)
	drawText(img, chartX+14, chartY+12, 2, "DAILY ACTIVITY", colMuted)

	// Legend
	lx := chartX + chartW - 250
	fillRect(img, lx, chartY+15, 10, 10, colJoins)
	drawText(img, lx+15, chartY+13, 2, "JOIN", colMuted)
	fillRect(img, lx+80, chartY+15, 10, 10, colFlags)
	drawText(img, lx+95, chartY+13, 2, "FLAG", colMuted)
	fillRect(img, lx+160, chartY+15, 10, 10, colBans)
	drawText(img, lx+175, chartY+13, 2, "BAN", colMuted)

	maxVal := 1
	for _, d := range stats.Days {
		if d.Joins > maxVal {
			maxVal = d.Joins
		}
		if d.Flags > maxVal {
			maxVal = d.Flags
		}
		if d.Bans > maxVal {
			maxVal = d.Bans
		}
	}

	plotTop := chartY + 42
	plotBot := chartY + chartH - 28
	plotH := plotBot - plotTop
	for g := 0; g <= 3; g++ {
		gy := plotTop + (plotH*g)/3
		fillRect(img, chartX+14, gy, chartW-28, 1, colGrid)
	}

	if len(stats.Days) > 0 {
		groupW := (chartW - 40) / len(stats.Days)
		barW := 18
		barGap := 4
		for i, d := range stats.Days {
			gx := chartX + 20 + i*groupW + (groupW-(3*barW+2*barGap))/2
			vals := []struct {
				v   int
				col color.RGBA
			}{
				{d.Joins, colJoins},
				{d.Flags, colFlags},
				{d.Bans, colBans},
			}
			for j, bv := range vals {
				bx := gx + j*(barW+barGap)
				bh := 0
				if bv.v > 0 {
					bh = (bv.v * plotH) / maxVal
					if bh < 3 {
						bh = 3
					}
				}
				if bh > 0 {
					fillRect(img, bx, plotBot-bh, barW, bh, bv.col)
					vs := fmt.Sprintf("%d", bv.v)
					vx := bx + (barW-textWidth(vs, 1))/2
					vy := plotBot - bh - 10
					if vy < chartY+32 {
						vy = chartY + 32
					}
					drawText(img, vx, vy, 1, vs, colText)
				}
			}
			dayLabel := d.Date
			if len(dayLabel) >= 10 {
				dayLabel = dayLabel[5:10]
			}
			dx := gx + (3*barW+2*barGap-textWidth(dayLabel, 2))/2
			drawText(img, dx, plotBot+7, 2, dayLabel, colMuted)
		}
	}

	// Bottom Panel: Top Triggers
	const botX, botY, botW, botH = 20, 328, 760, 96
	drawCard(img, botX, botY, botW, botH, colCard, colBorder)
	drawText(img, botX+14, botY+10, 2, "TOP TRIGGERS (7D)", colMuted)
	msgLabel := fmt.Sprintf("MSGS: %d", stats.TotalMessages)
	drawText(img, botX+botW-14-textWidth(msgLabel, 2), botY+10, 2, msgLabel, colGreen)

	if len(stats.TopTriggers) == 0 {
		drawText(img, botX+14, botY+44, 2, "NO FLAGGED EVENTS IN LAST 7 DAYS", colMuted)
	} else {
		maxTrig := stats.TopTriggers[0].Count
		if maxTrig < 1 {
			maxTrig = 1
		}
		colW := (botW - 42) / 2
		for i, tr := range stats.TopTriggers {
			if i >= 4 {
				break
			}
			colIdx := i % 2
			rowIdx := i / 2
			tx := botX + 14 + colIdx*(colW+14)
			ty := botY + 34 + rowIdx*28
			name := tr.Name
			if len(name) > 20 {
				name = name[:20]
			}
			drawText(img, tx, ty, 2, name, colText)
			cntStr := fmt.Sprintf("%d", tr.Count)
			drawText(img, tx+colW-textWidth(cntStr, 2), ty, 2, cntStr, colFlags)
			barMaxW := colW
			bw := (tr.Count * barMaxW) / maxTrig
			if bw < 4 {
				bw = 4
			}
			fillRect(img, tx, ty+17, barMaxW, 4, colGrid)
			fillRect(img, tx, ty+17, bw, 4, colJoins)
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func fillRect(img *image.RGBA, x, y, w, h int, c color.Color) {
	if w <= 0 || h <= 0 {
		return
	}
	r := image.Rect(x, y, x+w, y+h).Intersect(img.Bounds())
	draw.Draw(img, r, &image.Uniform{c}, image.Point{}, draw.Src)
}

func drawCard(img *image.RGBA, x, y, w, h int, fill, border color.Color) {
	fillRect(img, x, y, w, h, fill)
	fillRect(img, x, y, w, 1, border)
	fillRect(img, x, y+h-1, w, 1, border)
	fillRect(img, x, y, 1, h, border)
	fillRect(img, x+w-1, y, 1, h, border)
}

func textWidth(s string, scale int) int {
	if len(s) == 0 {
		return 0
	}
	return len(s)*6*scale - scale
}

func drawText(img *image.RGBA, x, y, scale int, s string, c color.Color) {
	s = strings.ToUpper(s)
	cx := x
	for _, r := range s {
		glyph, ok := font5x7[r]
		if !ok {
			glyph = font5x7[' ']
		}
		for row := 0; row < 7; row++ {
			bits := glyph[row]
			for col := 0; col < 5; col++ {
				if (bits>>(4-col))&1 == 1 {
					fillRect(img, cx+col*scale, y+row*scale, scale, scale, c)
				}
			}
		}
		cx += 6 * scale
	}
}

// 5x7 pixel font for crisp dependency-free PNG rendering.
var font5x7 = map[rune][7]uint8{
	' ': {0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
	'.': {0x00, 0x00, 0x00, 0x00, 0x00, 0x0C, 0x0C},
	':': {0x00, 0x0C, 0x0C, 0x00, 0x0C, 0x0C, 0x00},
	'-': {0x00, 0x00, 0x00, 0x1F, 0x00, 0x00, 0x00},
	'_': {0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x1F},
	'/': {0x01, 0x02, 0x04, 0x08, 0x10, 0x00, 0x00},
	'(': {0x02, 0x04, 0x08, 0x08, 0x08, 0x04, 0x02},
	')': {0x08, 0x04, 0x02, 0x02, 0x02, 0x04, 0x08},
	'0': {0x0E, 0x11, 0x13, 0x15, 0x19, 0x11, 0x0E},
	'1': {0x04, 0x0C, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'2': {0x0E, 0x11, 0x01, 0x02, 0x04, 0x08, 0x1F},
	'3': {0x1F, 0x02, 0x04, 0x02, 0x01, 0x11, 0x0E},
	'4': {0x02, 0x06, 0x0A, 0x12, 0x1F, 0x02, 0x02},
	'5': {0x1F, 0x10, 0x1E, 0x01, 0x01, 0x11, 0x0E},
	'6': {0x06, 0x08, 0x10, 0x1E, 0x11, 0x11, 0x0E},
	'7': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x08, 0x08},
	'8': {0x0E, 0x11, 0x11, 0x0E, 0x11, 0x11, 0x0E},
	'9': {0x0E, 0x11, 0x11, 0x0F, 0x01, 0x02, 0x0C},
	'A': {0x0E, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'B': {0x1E, 0x11, 0x11, 0x1E, 0x11, 0x11, 0x1E},
	'C': {0x0E, 0x11, 0x10, 0x10, 0x10, 0x11, 0x0E},
	'D': {0x1C, 0x12, 0x11, 0x11, 0x11, 0x12, 0x1C},
	'E': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x1F},
	'F': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x10},
	'G': {0x0E, 0x11, 0x10, 0x17, 0x11, 0x11, 0x0F},
	'H': {0x11, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'I': {0x0E, 0x04, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'J': {0x07, 0x02, 0x02, 0x02, 0x02, 0x12, 0x0C},
	'K': {0x11, 0x12, 0x14, 0x18, 0x14, 0x12, 0x11},
	'L': {0x10, 0x10, 0x10, 0x10, 0x10, 0x10, 0x1F},
	'M': {0x11, 0x1B, 0x15, 0x15, 0x11, 0x11, 0x11},
	'N': {0x11, 0x19, 0x15, 0x13, 0x11, 0x11, 0x11},
	'O': {0x0E, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E},
	'P': {0x1E, 0x11, 0x11, 0x1E, 0x10, 0x10, 0x10},
	'Q': {0x0E, 0x11, 0x11, 0x11, 0x15, 0x12, 0x0D},
	'R': {0x1E, 0x11, 0x11, 0x1E, 0x14, 0x12, 0x11},
	'S': {0x0F, 0x10, 0x10, 0x0E, 0x01, 0x01, 0x1E},
	'T': {0x1F, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04},
	'U': {0x11, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E},
	'V': {0x11, 0x11, 0x11, 0x11, 0x11, 0x0A, 0x04},
	'W': {0x11, 0x11, 0x11, 0x15, 0x15, 0x1B, 0x11},
	'X': {0x11, 0x11, 0x0A, 0x04, 0x0A, 0x11, 0x11},
	'Y': {0x11, 0x11, 0x0A, 0x04, 0x04, 0x04, 0x04},
	'Z': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x10, 0x1F},
}
