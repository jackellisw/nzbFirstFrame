package result

import (
	"bytes"
	"reflect"
	"testing"
	"time"

	"github.com/jackellisw/nzbfirstframe/internal/config"
)

const ms = Millis(time.Millisecond)

var startup = Probe{Kind: Startup}

func sample(l config.Layer, latency Millis, err string) Sample {
	return Sample{Target: "t", Layer: l, Probe: startup, Latency: latency, Error: err}
}

func report(samples ...Sample) *Report {
	return &Report{
		Layers:  []config.Layer{config.LayerJellyfin, config.LayerRclone, config.LayerInfinidysk, config.LayerUsenet},
		Probes:  []Probe{startup},
		Targets: []Target{{Name: "t"}},
		Samples: samples,
	}
}

func TestSummarizeStats(t *testing.T) {
	r := report(
		sample(config.LayerRclone, 400*ms, ""),
		sample(config.LayerRclone, 100*ms, ""),
		sample(config.LayerRclone, 300*ms, ""),
		sample(config.LayerRclone, 200*ms, ""),
		sample(config.LayerRclone, 0, "timeout"),
		sample(config.LayerRclone, 0, "timeout"),
	)
	got := r.Summarize()[Key{"t", startup, config.LayerRclone}]
	want := Stats{
		Target: "t", Layer: config.LayerRclone, Probe: startup,
		N: 4, Failed: 2,
		Min: 100 * ms, P50: 250 * ms, P95: 385 * ms, Max: 400 * ms, Mean: 250 * ms,
		Errors: []string{"timeout"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %#v\nwant %#v", got, want)
	}
}

func TestAllFailedCellIsNotOK(t *testing.T) {
	r := report(sample(config.LayerUsenet, 0, "430 no such article"))
	st := r.Summarize()[Key{"t", startup, config.LayerUsenet}]
	if st.OK() || st.Failed != 1 || st.P50 != 0 {
		t.Errorf("got %+v", st)
	}
}

func TestAttributionSkipsFailedLayersAndKeepsNegativeHops(t *testing.T) {
	r := report(
		sample(config.LayerJellyfin, 900*ms, ""),
		sample(config.LayerRclone, 0, "boom"), // skipped: nothing succeeded
		sample(config.LayerInfinidysk, 1000*ms, ""),
		sample(config.LayerUsenet, 300*ms, ""),
	)
	got := r.Attribution(r.Summarize(), "t", startup)
	want := []Hop{
		{Layer: config.LayerUsenet, Total: 300 * ms, Added: 300 * ms},
		{Layer: config.LayerInfinidysk, Total: 1000 * ms, Added: 700 * ms},
		{Layer: config.LayerJellyfin, Total: 900 * ms, Added: -100 * ms},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %#v\nwant %#v", got, want)
	}
}

func TestAttributionNeedsTwoLayers(t *testing.T) {
	r := report(sample(config.LayerRclone, 100*ms, ""))
	if got := r.Attribution(r.Summarize(), "t", startup); got != nil {
		t.Errorf("want nil, got %+v", got)
	}
}

func TestWriteReadRoundTrip(t *testing.T) {
	seek := Probe{Kind: Seek, Point: "50%"}
	r := report(
		sample(config.LayerJellyfin, Millis(1234567*time.Microsecond), ""),
		Sample{Target: "t", Layer: config.LayerRclone, Probe: seek, Offset: 60000 * ms, Iteration: 2, Error: "x"},
	)
	r.Probes = append(r.Probes, seek)
	r.Started = time.Date(2026, 12, 14, 20, 0, 0, 0, time.UTC)
	var buf bytes.Buffer
	if err := r.Write(&buf); err != nil {
		t.Fatal(err)
	}
	got, err := Read(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, r) {
		t.Errorf("round trip changed the report:\ngot  %#v\nwant %#v", got, r)
	}
}

func TestReadRejectsOtherJSON(t *testing.T) {
	if _, err := Read(bytes.NewBufferString(`{"hello":"world"}`)); err == nil {
		t.Error("want an error for JSON that isn't a report")
	}
}
