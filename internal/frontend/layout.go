package frontend

import (
	"fmt"
	"strings"

	"kli-map/internal/backend"
	"kli-map/internal/render"
)

func (a *app) rows(width, height int, phase int) []string {
	if a.atlas != nil {
		return a.atlasRows(width, height, phase)
	}
	// Leave the terminal's final column untouched to avoid auto-wrap.
	width, height = min(320, width-1), min(120, height)
	if width <= 0 || height <= 0 {
		return nil
	}
	title := "KLI-MAP"
	if a.demo {
		title += "  [SYNTHETIC DEMO]"
	}
	if width < 60 || height < 12 {
		return []string{render.Fit(title, width), render.Fit("Resize terminal   Q quit", width)}[:min(height, 2)]
	}
	rows := make([]string, height)
	rows[0] = render.Styled("1;36", render.Fit(title, width))
	rows[1] = render.Fit(a.heading(phase), width)
	rows[2] = render.Fit(a.summary(), width)
	rows[3] = strings.Repeat("─", width)
	const firstRow = 4
	listHeight := height - firstRow - 5
	a.offset = min(a.offset, max(0, a.count()-listHeight))
	if a.index < a.offset {
		a.offset = a.index
	} else if a.index >= a.offset+listHeight {
		a.offset = a.index - listHeight + 1
	}
	for i := a.offset; i < min(a.offset+listHeight, a.count()); i++ {
		rows[firstRow+i-a.offset] = a.listRow(i, width)
	}
	if a.count() == 0 && !a.busy() {
		switch {
		case a.target.Volume == "":
			rows[firstRow] = "No local mounted volumes to show."
		case a.view.Current.State == backend.Complete:
			rows[firstRow] = "Empty directory."
		default:
			rows[firstRow] = "No entries available."
		}
	}
	if a.count() > listHeight {
		rows[height-5] = fmt.Sprintf("%d–%d of %d", a.offset+1, min(a.offset+listHeight, a.count()), a.count())
	}
	rows[height-4] = strings.Repeat("─", width)
	rows[height-3] = render.Fit(a.selection(), width)
	message := a.message
	if message == "" && a.target.Volume != "" {
		message = a.view.Issue
	}
	rows[height-2] = render.Styled("33", render.Fit(message, width))
	rows[height-1] = render.Fit("↑↓ / J K move   Enter open or inspect   ← back   R refresh   Esc cancel   Q quit", width)
	return rows
}

func (a *app) heading(phase int) string {
	text := "Local volumes"
	if v, ok := a.volume(a.target.Volume); ok {
		text = v.Name
		if a.target.Path != "" {
			text += " / " + a.target.Path
		}
	}
	if a.busy() {
		steps := [...]string{"◐", "◓", "◑", "◒"}
		return steps[phase%len(steps)] + " " + text
	}
	return text
}

func (a *app) summary() string {
	if a.target.Volume == "" {
		if a.busy() {
			return "Discovering local volumes"
		}
		return fmt.Sprintf("%d volumes   File size mode: %s", len(a.volumes), a.mode)
	}
	v, _ := a.volume(a.target.Volume)
	status := a.view.Current.State.String()
	if a.busy() && (a.pending != nil && a.pending.kind == discover || a.result != nil && !a.discard && a.job.kind == discover) {
		status = "Refreshing volumes"
	}
	volume := "free space unavailable"
	if v.Space.Known {
		volume = fmt.Sprintf("%s free on volume", formatBytes(v.Space.Free))
	}
	return fmt.Sprintf("%s   %s %s   %s   %d visited", status, formatBytes(a.view.Current.Bytes), a.mode, volume, a.view.Visited)
}

func (a *app) listRow(i, width int) string {
	marker := "  "
	if i == a.index {
		marker = render.Styled("1;36", "> ")
	}
	bars := min(28, width/4)
	const stateWidth = 17
	const sizeWidth = 11
	nameWidth := width - stateWidth - sizeWidth - bars - 8
	if a.target.Volume == "" {
		v := a.volumes[i]
		kind := v.Filesystem
		if v.Removable {
			kind = "Removable"
		}
		size, bar := "—", strings.Repeat("·", bars)
		if v.Space.Known {
			size = formatBytes(v.Space.Total)
			if used, ok := v.Space.Used(); ok {
				bar = render.Progress(bars, used, v.Space.Total, true)
			}
		}
		return marker + render.Pad(v.Name, nameWidth) + "  " + render.Pad(kind, stateWidth) + "  " + render.Pad(size, sizeWidth) + "  " + bar
	}
	n := a.view.Children[i]
	size, bar := "—", strings.Repeat("·", bars)
	if n.State == backend.Complete || n.State == backend.Partial || n.State == backend.Scanning || n.State == backend.Canceled {
		size = formatBytes(n.Bytes)
		bar = render.Progress(bars, n.Bytes, a.view.Current.Bytes, false)
	}
	label := n.Name
	if n.Kind == backend.Directory {
		label += "/"
	}
	status := n.State.String()
	if n.Shared && n.State == backend.Complete {
		status = "Shared file"
	}
	return marker + render.Pad(label, nameWidth) + "  " + render.Pad(status, stateWidth) + "  " + render.Pad(size, sizeWidth) + "  " + bar
}

func (a *app) selection() string {
	if a.file != nil {
		return fmt.Sprintf("%s   %s %s   %d hard links", a.file.Name, formatBytes(a.file.Bytes), a.mode, a.file.Links)
	}
	if a.index < 0 || a.index >= a.count() {
		return ""
	}
	if a.target.Volume == "" {
		return describeVolume(a.volumes[a.index])
	}
	n := a.view.Children[a.index]
	text := fmt.Sprintf("%s   %s   %s", n.Name, n.Kind, n.State)
	if n.Shared {
		text += "   hard-link contribution"
	}
	return text
}

func describeVolume(v backend.Volume) string {
	if !v.Space.Known {
		if v.SpaceIssue() != "" {
			return v.Name + "   " + v.SpaceIssue()
		}
		return v.Name + "   Capacity unavailable"
	}
	total := formatBytes(v.Space.Total)
	if v.Space.TotalMayReflectQuota {
		total += " reported (may reflect quota)"
	}
	text := fmt.Sprintf("%s total   %s free   %s available", total, formatBytes(v.Space.Free), formatBytes(v.Space.Available))
	if used, ok := v.Space.Used(); ok {
		text = fmt.Sprintf("%s total   %s used   %s free   %s available", total, formatBytes(used), formatBytes(v.Space.Free), formatBytes(v.Space.Available))
	}
	if len(v.Mounts) > 0 {
		text += "   " + strings.Join(v.Mounts, ", ")
	}
	return text
}

func formatBytes(bytes uint64) string {
	if bytes < 1024 {
		return fmt.Sprintf("%d B", bytes)
	}
	value := float64(bytes)
	for _, unit := range [...]string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"} {
		value /= 1024
		if value < 1024 {
			return fmt.Sprintf("%.1f %s", value, unit)
		}
	}
	return "≥1024 EiB"
}
