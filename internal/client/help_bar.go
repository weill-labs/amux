package client

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/mattn/go-runewidth"
	"github.com/weill-labs/amux/internal/config"
	"github.com/weill-labs/amux/internal/render"
)

type helpBindingSelector struct {
	action string
	args   []string
}

type helpBarItem struct {
	keys string
	desc string
}

type helpSection struct {
	title string
	items []helpBarItem
}

// helpBarState is the keyboard-shortcuts panel shown by prefix + help. It
// holds the bindings grouped into sections; renderOverlay lays them out for
// the current terminal size.
type helpBarState struct {
	prefix    string
	closeKeys string
	sections  []helpSection
}

const (
	helpPanelIndent    = 2
	helpPanelColumnGap = 4
	helpPanelKeyGap    = 2
	// helpPanelMinLayoutRows keeps at least this many rows of panes visible
	// above the panel.
	helpPanelMinLayoutRows = 4
)

func (st *helpBarState) renderOverlay(width, height int) *render.HelpBarOverlay {
	if st == nil {
		return nil
	}
	lines := layoutHelpPanel(st, width, helpPanelMaxLines(height))
	if len(lines) == 0 {
		return nil
	}
	return &render.HelpBarOverlay{Lines: lines}
}

// helpPanelMaxLines returns how many rows the panel may use, or 0 for no
// limit when the height is unknown.
func helpPanelMaxLines(height int) int {
	if height <= 0 {
		return 0
	}
	return max(height-render.GlobalBarHeight-helpPanelMinLayoutRows, 1)
}

type helpDirection struct {
	arg   string
	label string
}

func buildHelpBar(kb *config.Keybindings) *helpBarState {
	if kb == nil {
		return nil
	}
	key := func(action string, args ...string) string {
		return helpBindingDisplay(kb, helpBindingSelector{action: action, args: args})
	}
	compass := []helpDirection{{"left", "left"}, {"down", "down"}, {"up", "up"}, {"right", "right"}}

	sections := compactHelpSections(
		helpSection{title: "Panes", items: []helpBarItem{
			helpDirectionalItem(kb, "focus", nil, "Focus ", "", compass...),
			{key("focus", "next"), "Focus next pane"},
			{key("split", "v", "--focus"), "Split left/right"},
			{key("split", "--focus"), "Split top/bottom"},
			{key("split", "root", "v", "--focus"), "Split window left/right"},
			{key("split", "root", "--focus"), "Split window top/bottom"},
			{key("spawn", "--auto"), "Add pane (column fill)"},
			{key("rename-pane"), "Rename pane"},
			{key("kill"), "Kill pane"},
		}},
		helpSection{title: "Layout", items: []helpBarItem{
			helpDirectionalItem(kb, "resize-active", []string{"2"}, "Resize ", "", compass...),
			{key("equalize"), "Equalize columns"},
			{key("zoom"), "Zoom pane"},
			helpDirectionalItem(kb, "swap", nil, "Swap with ", " pane", helpDirection{"backward", "prev"}, helpDirection{"forward", "next"}),
			{key("undo"), "Undo pane close"},
		}},
		helpSection{title: "Windows", items: []helpBarItem{
			{key("new-window"), "New window"},
			{key("next-window"), "Next window"},
			{key("prev-window"), "Previous window"},
			{key("last-window"), "Last window"},
			{helpWindowNumberDisplay(kb), "Go to window"},
			{key("rename-window"), "Rename window"},
			{key("close-window"), "Close window"},
		}},
		helpSection{title: "Modes", items: []helpBarItem{
			{key("copy-mode"), "Copy / scroll mode"},
			{key("display-panes"), "Jump to pane by label"},
			{key("choose-tree"), "Choose window or pane"},
			{key("choose-window"), "Choose window"},
			{key("toggle-lead"), "Toggle lead pane"},
		}},
		helpSection{title: "Session", items: []helpBarItem{
			{key("reload"), "Reload amux"},
			{key("detach"), "Detach"},
			{key("help"), "Close help"},
		}},
	)
	if len(sections) == 0 {
		return nil
	}
	return &helpBarState{
		prefix:    formatKeyName(kb.Prefix),
		closeKeys: helpBarJoinParts(key("help"), "esc"),
		sections:  sections,
	}
}

// helpDirectionalItem folds the bindings of one action over several
// directions into a single row, describing only the directions that are bound.
func helpDirectionalItem(kb *config.Keybindings, action string, trailing []string, descPrefix, descSuffix string, dirs ...helpDirection) helpBarItem {
	keys := make([]string, 0, len(dirs))
	labels := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		args := append([]string{dir.arg}, trailing...)
		k := helpBindingDisplay(kb, helpBindingSelector{action: action, args: args})
		if k == "" {
			continue
		}
		keys = append(keys, k)
		labels = append(labels, dir.label)
	}
	if len(keys) == 0 {
		return helpBarItem{}
	}
	return helpBarItem{keys: strings.Join(keys, "/"), desc: descPrefix + strings.Join(labels, "/") + descSuffix}
}

func compactHelpSections(sections ...helpSection) []helpSection {
	result := make([]helpSection, 0, len(sections))
	for _, section := range sections {
		section.items = compactHelpBarItems(section.items...)
		if len(section.items) == 0 {
			continue
		}
		result = append(result, section)
	}
	return result
}

func compactHelpBarItems(items ...helpBarItem) []helpBarItem {
	result := make([]helpBarItem, 0, len(items))
	for _, item := range items {
		if item.keys == "" || item.desc == "" {
			continue
		}
		result = append(result, item)
	}
	return result
}

func helpBarJoinParts(parts ...string) string {
	return strings.Join(compactHelpKeys(parts...), " / ")
}

func compactHelpKeys(keys ...string) []string {
	result := make([]string, 0, len(keys))
	for _, key := range keys {
		if key == "" {
			continue
		}
		result = append(result, key)
	}
	return result
}

// helpColumn is one column of the panel: one or more sections stacked with a
// blank line between them, keys aligned to the column's widest key.
type helpColumn struct {
	sections []helpSection
	keyWidth int
	width    int
	height   int
}

func newHelpColumn(sections []helpSection) helpColumn {
	col := helpColumn{sections: sections}
	descWidth := 0
	for i, section := range sections {
		if i > 0 {
			col.height++
		}
		col.height += 1 + len(section.items)
		col.width = max(col.width, runewidth.StringWidth(section.title))
		for _, item := range section.items {
			col.keyWidth = max(col.keyWidth, runewidth.StringWidth(item.keys))
			descWidth = max(descWidth, runewidth.StringWidth(item.desc))
		}
	}
	col.width = max(col.width, col.keyWidth+helpPanelKeyGap+descWidth)
	return col
}

func (col helpColumn) lines() [][]render.HelpSpan {
	lines := make([][]render.HelpSpan, 0, col.height)
	for i, section := range col.sections {
		if i > 0 {
			lines = append(lines, []render.HelpSpan{{Text: helpPad("", col.width)}})
		}
		lines = append(lines, []render.HelpSpan{{Text: helpPad(section.title, col.width), Style: render.HelpSpanSection}})
		for _, item := range section.items {
			lines = append(lines, []render.HelpSpan{
				{Text: helpPad(item.keys, col.keyWidth+helpPanelKeyGap), Style: render.HelpSpanKey},
				{Text: helpPad(item.desc, col.width-col.keyWidth-helpPanelKeyGap), Style: render.HelpSpanDesc},
			})
		}
	}
	return lines
}

func helpPad(text string, width int) string {
	if pad := width - runewidth.StringWidth(text); pad > 0 {
		return text + strings.Repeat(" ", pad)
	}
	return text
}

// chooseHelpColumns splits the sections, in order, into side-by-side columns
// that fit width. It picks the shortest arrangement, preferring more columns
// on ties; when nothing fits it stacks every section in one column.
func chooseHelpColumns(sections []helpSection, width int) []helpColumn {
	n := len(sections)
	if n == 0 {
		return nil
	}
	var best []helpColumn
	bestHeight := 0
	for mask := 0; mask < 1<<(n-1); mask++ {
		cols := make([]helpColumn, 0, n)
		start, total, height := 0, 0, 0
		for i := 1; i <= n; i++ {
			if i < n && mask&(1<<(i-1)) == 0 {
				continue
			}
			col := newHelpColumn(sections[start:i])
			cols = append(cols, col)
			total += col.width
			height = max(height, col.height)
			start = i
		}
		total += helpPanelColumnGap * (len(cols) - 1)
		if total > width {
			continue
		}
		if best == nil || height < bestHeight || (height == bestHeight && len(cols) > len(best)) {
			best, bestHeight = cols, height
		}
	}
	if best == nil {
		return []helpColumn{newHelpColumn(sections)}
	}
	return best
}

func helpColumnGridLines(cols []helpColumn) [][]render.HelpSpan {
	height := 0
	colLines := make([][][]render.HelpSpan, len(cols))
	for i, col := range cols {
		colLines[i] = col.lines()
		height = max(height, len(colLines[i]))
	}
	grid := make([][]render.HelpSpan, 0, height)
	for row := 0; row < height; row++ {
		line := []render.HelpSpan{{Text: strings.Repeat(" ", helpPanelIndent)}}
		pending := 0
		for i, col := range cols {
			if i > 0 {
				pending += helpPanelColumnGap
			}
			if row >= len(colLines[i]) {
				pending += col.width
				continue
			}
			if pending > 0 {
				line = append(line, render.HelpSpan{Text: strings.Repeat(" ", pending)})
				pending = 0
			}
			line = append(line, colLines[i][row]...)
		}
		grid = append(grid, trimHelpLine(line))
	}
	return grid
}

// trimHelpLine drops trailing padding so lines end at their last visible text.
func trimHelpLine(line []render.HelpSpan) []render.HelpSpan {
	for len(line) > 0 {
		last := line[len(line)-1]
		trimmed := strings.TrimRight(last.Text, " ")
		if trimmed != "" {
			line[len(line)-1].Text = trimmed
			return line
		}
		line = line[:len(line)-1]
	}
	return line
}

func helpTitleLine(st *helpBarState, width int) []render.HelpSpan {
	line := []render.HelpSpan{
		{Text: strings.Repeat(" ", helpPanelIndent)},
		{Text: "Keyboard shortcuts", Style: render.HelpSpanTitle},
	}
	if st.prefix != "" {
		line = append(line,
			render.HelpSpan{Text: "  ·  press ", Style: render.HelpSpanDesc},
			render.HelpSpan{Text: st.prefix, Style: render.HelpSpanKey},
			render.HelpSpan{Text: ", then a key", Style: render.HelpSpanDesc},
		)
	}
	used := 0
	for _, span := range line {
		used += runewidth.StringWidth(span.Text)
	}
	if rule := width - used - 1 - helpPanelIndent; rule > 0 {
		line = append(line, render.HelpSpan{Text: " " + strings.Repeat("─", rule), Style: render.HelpSpanRule})
	}
	return line
}

func helpFooterLine(st *helpBarState) []render.HelpSpan {
	return []render.HelpSpan{
		{Text: strings.Repeat(" ", helpPanelIndent)},
		{Text: st.closeKeys, Style: render.HelpSpanKey},
		{Text: "  close", Style: render.HelpSpanDesc},
	}
}

// layoutHelpPanel lays the panel out for a terminal width wide, using at most
// maxLines rows (0 means no limit). When rows are short it drops the spacing
// lines first, then the footer, then cuts the columns off with an ellipsis.
func layoutHelpPanel(st *helpBarState, width, maxLines int) [][]render.HelpSpan {
	if st == nil || len(st.sections) == 0 || width <= 0 {
		return nil
	}
	title := helpTitleLine(st, width)
	grid := helpColumnGridLines(chooseHelpColumns(st.sections, width-2*helpPanelIndent))
	footer := helpFooterLine(st)
	blank := []render.HelpSpan(nil)

	layouts := [][][]render.HelpSpan{
		slices.Concat([][]render.HelpSpan{title, blank}, grid, [][]render.HelpSpan{blank, footer}),
		slices.Concat([][]render.HelpSpan{title}, grid, [][]render.HelpSpan{footer}),
	}
	for _, lines := range layouts {
		if maxLines == 0 || len(lines) <= maxLines {
			return lines
		}
	}
	if maxLines < 2 {
		return [][]render.HelpSpan{title}
	}
	cut := slices.Clone(grid[:maxLines-2])
	more := []render.HelpSpan{
		{Text: strings.Repeat(" ", helpPanelIndent)},
		{Text: fmt.Sprintf("… %d more rows; enlarge the terminal to see them", len(grid)-len(cut)), Style: render.HelpSpanDesc},
	}
	return slices.Concat([][]render.HelpSpan{title}, cut, [][]render.HelpSpan{more})
}

func helpBindingDisplay(kb *config.Keybindings, selector helpBindingSelector) string {
	keys := helpBindingKeys(kb, selector)
	if len(keys) == 0 {
		return ""
	}
	return strings.Join(keys, "/")
}

func helpBindingKeys(kb *config.Keybindings, selector helpBindingSelector) []string {
	if kb == nil {
		return nil
	}
	keys := make([]string, 0, 1)
	for key, binding := range kb.Bindings {
		if binding.Action != selector.action || !slices.Equal(binding.Args, selector.args) {
			continue
		}
		keys = append(keys, formatKeyName(key))
	}
	sort.Strings(keys)
	return keys
}

func helpWindowNumberDisplay(kb *config.Keybindings) string {
	if kb == nil {
		return ""
	}
	numbers := make([]int, 0)
	for _, binding := range kb.Bindings {
		if binding.Action != "select-window" || len(binding.Args) != 1 {
			continue
		}
		n, err := strconv.Atoi(binding.Args[0])
		if err != nil {
			continue
		}
		numbers = append(numbers, n)
	}
	if len(numbers) == 0 {
		return ""
	}
	sort.Ints(numbers)
	numbers = slices.Compact(numbers)
	if len(numbers) == 1 {
		return strconv.Itoa(numbers[0])
	}
	contiguous := true
	for i := 1; i < len(numbers); i++ {
		if numbers[i] != numbers[i-1]+1 {
			contiguous = false
			break
		}
	}
	if contiguous {
		return fmt.Sprintf("%d-%d", numbers[0], numbers[len(numbers)-1])
	}
	parts := make([]string, 0, len(numbers))
	for _, n := range numbers {
		parts = append(parts, strconv.Itoa(n))
	}
	return strings.Join(parts, "/")
}

func helpBarConsumedEvents(events []decodedInputEvent, kb *config.Keybindings) int {
	if len(events) == 0 {
		return 0
	}
	if kb == nil {
		return 1
	}
	first, ok := events[0].event.(uv.KeyPressEvent)
	if !ok || !keyPressMatchesByte(first, kb.Prefix) {
		return 1
	}
	if len(events) < 2 {
		return 0
	}
	second, ok := events[1].event.(uv.KeyPressEvent)
	if !ok {
		return 0
	}
	for key, binding := range kb.Bindings {
		if binding.Action == "help" && keyPressMatchesByte(second, key) {
			return 2
		}
	}
	return 0
}

func (cr *ClientRenderer) HelpBarActive() bool {
	return cr.loadState().ui.helpBar != nil
}

func (cr *ClientRenderer) ShowHelpBar(kb *config.Keybindings) bool {
	if cr.renderer.VisibleLayout() == nil {
		return false
	}
	bar := buildHelpBar(kb)
	if bar == nil {
		return false
	}
	result := cr.reduceUI(uiActionShowHelpBar{bar: bar})
	cr.emitUIEvents(result.uiEvents)
	return true
}

func (cr *ClientRenderer) HideHelpBar() bool {
	changed, result := updateClientStateValue(cr, func(next *clientSnapshot) (bool, clientUIResult) {
		changed := next.ui.helpBar != nil
		return changed, next.ui.reduce(uiActionHideHelpBar{})
	})
	cr.emitUIEvents(result.uiEvents)
	return changed
}

func toggleHelpBarOnRenderLoop(cr *ClientRenderer, msgCh chan<- *RenderMsg, kb *config.Keybindings) bool {
	return callLocalRenderAction[bool](cr, msgCh, func(cr *ClientRenderer) localRenderResult {
		if cr.HelpBarActive() {
			cr.HideHelpBar()
			return localRenderResult{
				effects: overlayRenderNowResult().effects,
				value:   true,
			}
		}
		if !cr.ShowHelpBar(kb) {
			return localRenderResult{value: false}
		}
		return localRenderResult{
			effects: overlayRenderNowResult().effects,
			value:   true,
		}
	})
}

func dismissHelpBarOnRenderLoop(cr *ClientRenderer, msgCh chan<- *RenderMsg) bool {
	return callLocalRenderAction[bool](cr, msgCh, func(cr *ClientRenderer) localRenderResult {
		if !cr.HelpBarActive() {
			return localRenderResult{value: false}
		}
		cr.HideHelpBar()
		return localRenderResult{
			effects: overlayRenderNowResult().effects,
			value:   true,
		}
	})
}
