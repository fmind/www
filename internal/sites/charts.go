package sites

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
)

func plotCoord(value float64) string {
	return fmt.Sprintf("%.2f", value)
}

func chartNumber(value float64) string {
	for _, u := range []struct {
		suffix string
		scale  float64
	}{{"T", 1e12}, {"B", 1e9}, {"M", 1e6}, {"k", 1e3}} {
		if value >= u.scale {
			return strconv.FormatFloat(value/u.scale, 'g', -1, 64) + u.suffix
		}
	}
	return strconv.FormatFloat(value, 'g', -1, 64)
}

func perUnit(value float64, unit string) string {
	text := FormatDecimal(value, 0)
	if unit == "day" {
		text = FormatNumberWithSuffix(value)
	}
	noun := "requests"
	if text == "1" {
		noun = "request"
	}
	return text + " " + noun + "/" + unit
}

func sparseTicks(values []float64) []float64 {
	if len(values) <= 5 {
		return values
	}
	out := make([]float64, 5)
	for i := range 5 {
		idx := int(math.Round(float64(i) * float64(len(values)-1) / 4))
		out[i] = values[idx]
	}
	return out
}

type indexedAPI struct {
	series int
	api    APIComparison
}

func buildCostLines(inputs HostingInputs, est HostingEstimate, available []indexedAPI, minRequests, logSpan float64, xCoord, yCoord func(float64) string) []PlotLine {
	fleetPts := make([]string, 61)
	apiPts := make([][]string, len(available))
	for i := range available {
		apiPts[i] = make([]string, 61)
	}
	for idx := range 61 {
		req := minRequests * math.Pow(10, logSpan*float64(idx)/60)
		fleetPts[idx] = xCoord(req) + "," + yCoord(est.TotalMonthlyUSD)
		for ai, item := range available {
			total, _ := APIMonthlyCost(inputs, item.api.Baseline, req)
			apiPts[ai][idx] = xCoord(req) + "," + yCoord(total)
		}
	}
	lines := make([]PlotLine, 0, 1+len(available))
	lines = append(lines, PlotLine{Name: "GKE fleet", Points: strings.Join(fleetPts, " "), Series: 0})
	for ai, item := range available {
		lines = append(lines, PlotLine{Name: item.api.Baseline.Name, Points: strings.Join(apiPts[ai], " "), Series: item.series})
	}
	return lines
}

func buildCostFrames(inputs HostingInputs, est HostingEstimate, apis []APIComparison, dailyVals []float64, capacity float64, xCoord func(float64) string) ([]CostFrame, int) {
	frames := make([]CostFrame, len(dailyVals))
	selected := 0
	for i, daily := range dailyVals {
		sc := inputs
		sc.Mode = "advanced"
		sc.RequestsPerDay = daily
		req := daily * float64(inputs.ActiveDays)
		label := perUnit(daily, "day") + " · " + perUnit(req, "month")
		fit := "beyond this fleet's capacity"
		if req <= capacity {
			fit = "within modeled capacity"
		}
		var sb strings.Builder
		sb.WriteString(label + " · " + fit + ". GKE fleet " + FormatUSD2(est.TotalMonthlyUSD))
		for _, api := range apis {
			sb.WriteString(" · " + api.Baseline.Name)
			if api.RequestIssue != "" {
				sb.WriteString(" unavailable")
			} else {
				cost, _ := APIMonthlyCost(inputs, api.Baseline, req)
				sb.WriteByte(' ')
				sb.WriteString(FormatUSD2(cost))
			}
		}
		sb.WriteString(" per month.")
		frames[i] = CostFrame{X: xCoord(req), Label: label, Summary: sb.String(), URL: HostingURL(sc)}
		if daily == inputs.RequestsPerDay {
			selected = i
		}
	}
	return frames, selected
}

func plotDailyValues(current, maxRequests float64, activeDays int) []float64 {
	dailySet := map[float64]struct{}{current: {}}
	capDaily := min(10_000_000, maxRequests/float64(activeDays))
	for exp := range 8 {
		scale := math.Pow10(exp)
		for _, mult := range []float64{1, 2, 5} {
			if v := mult * scale; v <= capDaily {
				dailySet[v] = struct{}{}
			}
		}
	}
	dailyVals := make([]float64, 0, len(dailySet))
	for v := range dailySet {
		dailyVals = append(dailyVals, v)
	}
	slices.Sort(dailyVals)
	return dailyVals
}

func buildPlotTicks(minRequests, maxRequests, maxCost float64, xCoord, yCoord func(float64) string) (xTicks, yTicks []PlotTick) {
	var reqTicks []float64
	for exp := int(math.Log10(minRequests)); exp <= int(math.Log10(maxRequests)); exp++ {
		reqTicks = append(reqTicks, math.Pow10(exp))
	}
	costTicks := []float64{0}
	for exp := 0; exp <= int(math.Log10(maxCost)); exp++ {
		costTicks = append(costTicks, math.Pow10(exp))
	}
	for _, r := range sparseTicks(reqTicks) {
		xTicks = append(xTicks, PlotTick{Position: xCoord(r), Label: chartNumber(r)})
	}
	for _, c := range sparseTicks(costTicks) {
		yTicks = append(yTicks, PlotTick{Position: yCoord(c), Label: "$" + chartNumber(c)})
	}
	return xTicks, yTicks
}

// HostingCostPlot builds server-computed SVG coordinates and slider frames for the cost explorer.
func HostingCostPlot(inputs HostingInputs, est HostingEstimate, apis []APIComparison) CostPlot {
	capacity := min(est.CapacityTokensMonth/float64(inputs.OutputTokensRequest), est.CapacityRequestsDay*float64(inputs.ActiveDays))
	var available []indexedAPI
	var unavail []string
	maxBreakEven := 0.0
	for i, api := range apis {
		if api.RequestIssue != "" {
			unavail = append(unavail, api.Baseline.Name+": "+api.RequestIssue)
			continue
		}
		available = append(available, indexedAPI{series: i + 1, api: api})
		maxBreakEven = max(maxBreakEven, api.BreakEvenRequests)
	}
	maxDaily := min(10_000_000, max(inputs.requestsOrMin(), maxBreakEven/float64(inputs.ActiveDays)*1.2, capacity/float64(inputs.ActiveDays)*1.2))
	minRequests := math.Pow(10, math.Floor(math.Log10(float64(inputs.ActiveDays))))
	maxRequests := math.Pow(10, math.Ceil(math.Log10(max(10, maxDaily)*float64(inputs.ActiveDays))))
	logSpan := math.Log10(maxRequests / minRequests)

	xCoord := func(requests float64) string {
		return plotCoord(130 + math.Log10(max(minRequests, requests)/minRequests)/logSpan*590)
	}
	maxCost := est.TotalMonthlyUSD
	for _, item := range available {
		c, _ := APIMonthlyCost(inputs, item.api.Baseline, maxRequests)
		maxCost = max(maxCost, c)
	}
	maxCost = math.Pow(10, math.Ceil(math.Log10(max(1, maxCost))))
	yCoord := func(cost float64) string {
		return plotCoord(300 - math.Log10(1+cost)/math.Log10(1+maxCost)*260)
	}

	capacityX, capacityWidth := "", ""
	if capacity >= minRequests && capacity <= maxRequests {
		capacityX = xCoord(capacity)
		cx, _ := strconv.ParseFloat(capacityX, 64)
		capacityWidth = plotCoord(720 - cx)
	}

	var breakEvens []PlotTick
	for _, item := range available {
		if item.api.BreakEvenRequests >= minRequests && item.api.BreakEvenRequests <= maxRequests {
			breakEvens = append(breakEvens, PlotTick{
				Position: xCoord(item.api.BreakEvenRequests),
				Label:    fmt.Sprintf("%s: %s requests/month", item.api.Baseline.Name, FormatDecimal(item.api.BreakEvenRequests, 0)),
			})
		}
	}

	dailyVals := plotDailyValues(inputs.RequestsPerDay, maxRequests, inputs.ActiveDays)
	lines := buildCostLines(inputs, est, available, minRequests, logSpan, xCoord, yCoord)
	frames, selected := buildCostFrames(inputs, est, apis, dailyVals, capacity, xCoord)
	xTicks, yTicks := buildPlotTicks(minRequests, maxRequests, maxCost, xCoord, yCoord)

	return CostPlot{
		CapacityX: capacityX, CapacityWidth: capacityWidth,
		CapacityLabel: FormatDecimal(capacity, 0) + " requests/month",
		FleetY:        yCoord(est.TotalMonthlyUSD),
		Lines:         lines, Frames: frames, XTicks: xTicks, YTicks: yTicks,
		BreakEvens: breakEvens, Selected: selected, Unavailable: unavail,
	}
}

func (inputs HostingInputs) requestsOrMin() float64 {
	return inputs.RequestsPerDay * 4
}
