package workspace

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"mewossh/internal/monitor"
	"mewossh/internal/ui/theme"

	"github.com/egoist/mygo/ui"
)

type serverColumnKind uint8

const (
	serverText serverColumnKind = iota
	serverNumber
	serverUsage
	serverEndpoint
	serverDate
	serverAction
)

type serverColumn struct {
	label string
	width float32
	kind  serverColumnKind
}

type serverCell struct {
	text   string
	number float64
}

type serverRow struct {
	cells   []serverCell
	process *monitor.Process
}

type serverOrder struct {
	column             int
	active, descending bool
}

func (order *serverOrder) selectColumn(i int, kind serverColumnKind) {
	if order.active && order.column == i {
		order.descending = !order.descending
		return
	}
	*order = serverOrder{column: i, active: true, descending: kind == serverUsage || kind == serverDate}
}

// Sort raw measurements, not their rounded display strings. Missing values
// stay last both ways; tie order follows the original sample.
func (order serverOrder) sort(rows []serverRow, cols []serverColumn) {
	if !order.active {
		return
	}
	i := order.column
	kind := cols[i].kind
	slices.SortStableFunc(rows, func(a, b serverRow) int {
		left, right := a.cells[i], b.cells[i]
		missing := func(v serverCell) bool { return v.text == "" || v.text == "—" || math.IsNaN(v.number) }
		if missing(left) && missing(right) {
			return 0
		}
		if missing(left) != missing(right) {
			if missing(left) {
				return 1
			}
			return -1
		}
		var d int
		if kind == serverNumber || kind == serverUsage || kind == serverEndpoint {
			d = cmp.Compare(left.number, right.number)
		}
		if d == 0 && (kind == serverText || kind == serverDate || kind == serverEndpoint) {
			d = strings.Compare(strings.ToLower(left.text), strings.ToLower(right.text))
		}
		if order.descending {
			return -d
		}
		return d
	})
}

func diskSizeValue(size string) float64 {
	size = strings.ToUpper(strings.TrimSpace(size))
	i := strings.IndexFunc(size, func(r rune) bool { return (r < '0' || r > '9') && r != '.' && r != ',' })
	if i < 0 {
		i = len(size)
	}
	n, err := strconv.ParseFloat(strings.ReplaceAll(size[:i], ",", "."), 64)
	if err != nil {
		return math.NaN()
	}
	unit := strings.TrimSpace(size[i:])
	unit = strings.TrimSuffix(strings.TrimSuffix(unit, "B"), "I")
	if unit == "" {
		return n
	}
	if pos := strings.Index("KMGTPE", unit); len(unit) == 1 && pos >= 0 {
		return math.Ldexp(n, 10*(pos+1))
	}
	return math.NaN()
}

func textValue(s string) serverCell { return serverCell{text: s} }

// Each header and its values share the same minimum width and share of
// remaining space. Below the minimum, they scroll horizontally as one unit.
func renderServerTable(u *ui.Context, p theme.Palette, key string, cols []serverColumn, rows []serverRow, order *serverOrder, action func(*monitor.Process)) {
	var minWidth float32
	for _, col := range cols {
		minWidth += col.width
	}
	rowH := float32(30)
	if action != nil {
		rowH = 34
	}
	if compactWorkspace(u) {
		rowH = 40
	}
	height := rowH*float32(len(rows)+1) + 6
	scroll := ui.ScrollHorizontal(u.Key(key)).FillWidth().MinWidth(0).Height(height).Shrink(0)
	width := scroll.LayoutBounds().W
	if width == 0 {
		w, _ := u.Size()
		inset := float32(24)
		if compactWorkspace(u) {
			inset = 12
		}
		width = min(760, w-inset) - 62
	}
	scroll.Children(func() {
		ui.Column(u).Width(max(width, minWidth)).Shrink(0).Children(func() {
			render := func(row serverRow, header bool) {
				line := ui.Row(u).FillWidth().Height(rowH).AlignItems(ui.Center)
				if header {
					line.Background(p.Dock).Radius(7)
				} else {
					line.BorderWidth(0, 0, 1, 0).BorderColor(p.BorderSubtle)
					if line.Hovered() {
						line.Background(p.Hover).Radius(6)
					}
				}
				line.Children(func() {
					for i, col := range cols {
						var cell ui.Element
						sortable := header && col.kind != serverAction
						if sortable {
							label := fmt.Sprintf(trUI("按%s排序"), col.label)
							switch col.label {
							case "CPU %":
								label = trUI("按 CPU")
							case trUI("内存 %"):
								label = trUI("按内存")
							}
							cell = ui.ButtonBase(u.Key(i)).Label(label).Radius(6).FocusRingColor(p.Accent)
						} else {
							cell = ui.Row(u.Key(i))
						}
						cell.Width(col.width).Height(rowH-2).Shrink(0).Padding(0, 8).Gap(4).AlignItems(ui.Center)
						if col.kind == serverAction {
							cell.Justify(ui.Center)
						} else {
							cell.Grow(col.width)
							cell.Justify(ui.Start)
						}
						cell.Children(func() {
							if !header {
								if col.kind == serverAction {
									action(row.process)
									return
								}
								text := firstServerValue(row.cells[i].text, "—")
								ui.Text(u, text).FontSize(12).TextColor(p.TextPrimary).SingleLine().MinWidth(0).Ellipsis("…").Tooltip(text)
								return
							}
							active := sortable && order.active && order.column == i
							ink := p.TextSecondary
							descending := order.descending
							if sortable {
								cell.AccessSelected(active)
								if active {
									ink = p.Accent
								}
								if cell.Hovered() {
									cell.Background(p.Hover)
									ink = p.TextPrimary
								}
								next := *order
								next.selectColumn(i, col.kind)
								if !active {
									descending = next.descending
								}
								direction := trUI("升序")
								if next.descending {
									direction = trUI("降序")
								}
								cell.Tooltip(col.label + " · " + direction)
								if cell.Clicked() {
									*order = next
								}
							}
							ui.Text(u, col.label).FontSize(11.5).FontWeight(500).TextColor(ink).MinWidth(0).SingleLine()
							if active || sortable && cell.Hovered() {
								icon := ui.Icon(u, theme.IconChevronD).FontSize(13).TextColor(ink).Shrink(0)
								if !descending {
									icon.Rotate(180)
								}
							}
						})
					}
				})
			}
			render(serverRow{}, true)
			for _, row := range rows {
				render(row, false)
			}
		})
	})
}
