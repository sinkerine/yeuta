package library

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/sinkerine/yeuta/api"
)

func filterbarFields() []filterbarField {
	return []filterbarField{
		{"text", "Text", func(f *api.Filter) { f.Text = nil }, filterbarText},
		{api.FacetRating, "Rating", func(f *api.Filter) { f.Rating = nil }, filterbarRating},
		filterbarMultiple(api.FacetFlag, "Flag", func(f *api.Filter) *[]api.Flag { return &f.Flag }),
		filterbarMultiple(api.FacetColorLabel, "Color label", func(f *api.Filter) *[]api.ColorLabel { return &f.ColorLabel }),
		{api.FacetEdited, "Edited", func(f *api.Filter) { f.Edited = nil }, filterbarEdited},
		{api.FacetCaptured, "Capture date", func(f *api.Filter) { f.Captured = nil }, filterbarDate},
		filterbarMultiple(api.FacetCamera, "Camera", func(f *api.Filter) *[]string { return &f.Camera }),
		filterbarMultiple(api.FacetLens, "Lens", func(f *api.Filter) *[]string { return &f.Lens }),
		filterbarNumber(api.FacetISO, "ISO", func(f *api.Filter) **api.NumberRange[int] { return &f.ISO }, strconv.Atoi),
		filterbarNumber(api.FacetAperture, "Aperture", func(f *api.Filter) **api.NumberRange[float64] { return &f.Aperture }, filterbarDecimal),
		filterbarNumber(api.FacetShutterSeconds, "Shutter (seconds)", func(f *api.Filter) **api.NumberRange[float64] { return &f.ShutterSeconds }, filterbarDecimal),
		filterbarNumber(api.FacetFocalMM, "Focal length (mm)", func(f *api.Filter) **api.NumberRange[float64] { return &f.FocalMM }, filterbarDecimal),
		filterbarMultiple(api.FacetOrientation, "Orientation", func(f *api.Filter) *[]string { return &f.Orientation }),
		filterbarMultiple(api.FacetTag, "Tag", func(f *api.Filter) *[]string { return &f.Tag }),
		{api.FacetLocation, "File location", func(f *api.Filter) { f.Location = nil }, filterbarLocation},
	}
}

func filterbarText(e *filterbarEditor, _ *ui.Signal[[]api.FilterValue]) {
	all := []api.TextField{api.TextFileName, api.TextFolder, api.TextTag, api.TextCamera, api.TextLens}
	labels := []string{"File name", "Folder", "Tag", "Camera", "Lens"}
	query, fields := "", all
	if text := e.draft.Peek().Text; text != nil {
		query, fields = text.Query, text.In
	}
	input := ui.NewSignal(query)
	scope := ui.NewSignalFunc(fields, slices.Equal)
	ui.TextInput(input).Placeholder("Search photos").Style(style.Width(150))
	ui.Row().Style(style.Wrap(true), style.Gap(4)).Children(func() {
		for i, field := range all {
			ui.Button(func() string { return filterbarChoice(labels[i], slices.Contains(scope.Get(), field)) }).OnClick(func() {
				if next := filterbarToggle(scope.Peek(), field); len(next) > 0 {
					scope.Set(next)
				}
			})
		}
	})
	ui.WatchFunc(func() api.TextFilter { return api.TextFilter{Query: strings.TrimSpace(input.Get()), In: scope.Get()} }, func(text, _ api.TextFilter) {
		e.edit(true, func(f *api.Filter) {
			f.Text = nil
			if text.Query != "" {
				f.Text = &text
			}
		})
	}, func(a, b api.TextFilter) bool { return a.Query == b.Query && slices.Equal(a.In, b.In) })
}

func filterbarRating(e *filterbarEditor, values *ui.Signal[[]api.FilterValue]) {
	op, value := string(api.RatingGTE), ""
	if rating := e.draft.Peek().Rating; rating != nil {
		op, value = string(rating.Op), strconv.Itoa(rating.Value)
	}
	operation, number := ui.NewSignal(op), ui.NewSignal(value)
	ui.SelectNamed(operation, []string{string(api.RatingGTE), string(api.RatingEQ), string(api.RatingLTE)}, func(op string) string {
		switch api.RatingOp(op) {
		case api.RatingEQ:
			return "Exactly"
		case api.RatingLTE:
			return "At most"
		default:
			return "At least"
		}
	}).Label("Rating comparison").Style(style.Width(103))
	ui.TextInput(number).Placeholder("Rating (0–5)").Style(style.Width(112))
	ui.Watch(func() [2]string { return [2]string{operation.Get(), number.Get()} }, func(values, _ [2]string) {
		n, err := strconv.Atoi(values[1])
		if values[1] != "" && (err != nil || n < api.MinRating || n > api.MaxRating) {
			e.problem.Set("Enter a rating from 0 to 5.")
			return
		}
		e.problem.Set("")
		e.edit(true, func(f *api.Filter) {
			f.Rating = nil
			if values[1] != "" {
				f.Rating = &api.RatingFilter{Op: api.RatingOp(values[0]), Value: n}
			}
		})
	})
	filterbarFacetButtons(values, func(value string) string { return value }, number.Set)
}

func filterbarEdited(e *filterbarEditor, values *ui.Signal[[]api.FilterValue]) {
	ui.Button("Any edit state").OnClick(func() { e.edit(false, func(f *api.Filter) { f.Edited = nil }) })
	filterbarFacetButtons(values, func(value string) string {
		on := e.draft.Get().Edited
		return filterbarChoice(map[string]string{"true": "Edited", "false": "Unedited"}[value], on != nil && strconv.FormatBool(*on) == value)
	}, func(value string) {
		on, err := strconv.ParseBool(value)
		if err == nil {
			e.edit(false, func(f *api.Filter) { f.Edited = &on })
		}
	})
}

func filterbarDate(e *filterbarEditor, values *ui.Signal[[]api.FilterValue]) {
	from, to := "", ""
	if rangeValue := e.draft.Peek().Captured; rangeValue != nil {
		from, to = rangeValue.From, rangeValue.To
	}
	filterbarBounds(e, "Date", from, to, values, func(from, to string) (func(*api.Filter), bool) {
		for _, value := range []string{from, to} {
			if value != "" {
				if _, err := time.Parse(time.DateOnly, value); err != nil {
					return nil, false
				}
			}
		}
		if from != "" && to != "" && from > to {
			return nil, false
		}
		return func(f *api.Filter) {
			f.Captured = nil
			if from != "" || to != "" {
				f.Captured = &api.CaptureDateRange{From: from, To: to}
			}
		}, true
	})
}

func filterbarNumber[T int | float64](key, label string, field func(*api.Filter) **api.NumberRange[T], parse func(string) (T, error)) filterbarField {
	return filterbarField{key, label, func(f *api.Filter) { *field(f) = nil }, func(e *filterbarEditor, values *ui.Signal[[]api.FilterValue]) {
		draft := e.draft.Peek()
		low, high := "", ""
		if value := *field(&draft); value != nil {
			if value.Min != nil {
				low = fmt.Sprint(*value.Min)
			}
			if value.Max != nil {
				high = fmt.Sprint(*value.Max)
			}
		}
		filterbarBounds(e, label, low, high, values, func(low, high string) (func(*api.Filter), bool) {
			var result api.NumberRange[T]
			for i, input := range []string{low, high} {
				if input == "" {
					continue
				}
				n, err := parse(input)
				if err != nil || n < 0 {
					return nil, false
				}
				if i == 0 {
					result.Min = &n
				} else {
					result.Max = &n
				}
			}
			if result.Min != nil && result.Max != nil && *result.Min > *result.Max {
				return nil, false
			}
			return func(f *api.Filter) {
				*field(f) = nil
				if result.Min != nil || result.Max != nil {
					*field(f) = &result
				}
			}, true
		})
	}}
}

func filterbarDecimal(value string) (float64, error) {
	n, err := strconv.ParseFloat(value, 64)
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, fmt.Errorf("expected a finite value")
	}
	return n, err
}

func filterbarBounds(e *filterbarEditor, label, low, high string, values *ui.Signal[[]api.FilterValue], parse func(string, string) (func(*api.Filter), bool)) {
	minValue, maxValue := ui.NewSignal(low), ui.NewSignal(high)
	minLabel, maxLabel := label+" min", label+" max"
	if label == "Date" {
		minLabel, maxLabel = "From (YYYY-MM-DD)", "To (YYYY-MM-DD)"
	}
	ui.TextInput(minValue).Placeholder(minLabel).Style(style.Width(148))
	ui.TextInput(maxValue).Placeholder(maxLabel).Style(style.Width(148))
	ui.Watch(func() [2]string {
		return [2]string{strings.TrimSpace(minValue.Get()), strings.TrimSpace(maxValue.Get())}
	}, func(current, _ [2]string) {
		change, ok := parse(current[0], current[1])
		if !ok {
			e.problem.Set("Enter a valid " + label + " range.")
			return
		}
		e.problem.Set("")
		e.edit(true, change)
	})
	filterbarFacetButtons(values, func(value string) string { return value }, func(value string) { minValue.Set(value); maxValue.Set(value) })
}

func filterbarMultiple[T ~string](key, label string, field func(*api.Filter) *[]T) filterbarField {
	return filterbarField{key, label, func(f *api.Filter) { *field(f) = nil }, func(e *filterbarEditor, values *ui.Signal[[]api.FilterValue]) {
		current := func() []T { draft := e.draft.Get(); return *field(&draft) }
		toggle := func(value string) {
			e.edit(false, func(f *api.Filter) { *field(f) = filterbarToggle(*field(f), T(value)) })
		}
		filterbarFacetButtons(values, func(value string) string { return filterbarChoice(value, slices.Contains(current(), T(value))) }, toggle)
		// A selected value can disappear from the facets when another predicate changes.
		ui.Dynamic(func() {
			for _, value := range current() {
				if !filterbarHasFacet(values.Get(), string(value)) {
					ui.Button("Remove " + string(value)).OnClick(func() { toggle(string(value)) })
				}
			}
		})
	}}
}

func filterbarLocation(e *filterbarEditor, values *ui.Signal[[]api.FilterValue]) {
	for _, on := range []bool{true, false} {
		heading := "On"
		if !on {
			heading = "Not on"
		}
		ui.Text(heading)
		current := func() []string {
			location := e.draft.Get().Location
			if location == nil {
				return nil
			}
			if on {
				return location.On
			}
			return location.NotOn
		}
		toggle := func(value string) {
			e.edit(false, func(f *api.Filter) {
				var location api.LocationFilter
				if f.Location != nil {
					location = *f.Location
				}
				if on {
					location.On = filterbarToggle(location.On, value)
				} else {
					location.NotOn = filterbarToggle(location.NotOn, value)
				}
				f.Location = nil
				if len(location.On) > 0 || len(location.NotOn) > 0 {
					f.Location = &location
				}
			})
		}
		filterbarFacetButtons(values, func(value string) string { return filterbarChoice(value, slices.Contains(current(), value)) }, toggle)
		ui.Dynamic(func() {
			for _, value := range current() {
				if !filterbarHasFacet(values.Get(), value) {
					ui.Button("Remove " + heading + " " + value).OnClick(func() { toggle(value) })
				}
			}
		})
	}
}

func filterbarChoice(label string, chosen bool) string {
	if chosen {
		return "✓ " + label
	}
	return label
}

func filterbarHasFacet(values []api.FilterValue, value string) bool {
	return slices.ContainsFunc(values, func(facet api.FilterValue) bool { return fmt.Sprint(facet.Value) == value })
}

func filterbarFacetButtons(values *ui.Signal[[]api.FilterValue], label func(string) string, choose func(string)) {
	ui.Row().Style(style.Wrap(true), style.Gap(4), style.Width(style.Fill)).Children(func() {
		ui.For(values, func(facet api.FilterValue) string { return fmt.Sprintf("%v:%d", facet.Value, facet.Count) }, func(facet api.FilterValue) {
			value := fmt.Sprint(facet.Value)
			ui.Button(func() string { return fmt.Sprintf("%s (%d)", label(value), facet.Count) }).Style(style.MaxWidth(style.Fill)).OnClick(func() { choose(value) })
		})
	})
}
