package consistency

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	zarr "github.com/solomonsealed/zarr-go"

	"github.com/solomonsealed/copc-go/las"
)

var (
	seedFlag   = flag.Int64("copc.seed", 0, "the seed of a live corpus (0 picks one, and logs it)")
	recordFlag = flag.Bool("copc.record", false, "re-record the corpus in testdata with the live tools")
)

// laszipCLI builds the harness around the system LASzip, or returns "" if there is
// no LASzip to link: the corpus then has no chunk cases written by LASzip. A LASzip
// that is there and doesn't build fails the test: the corpus would quietly shrink.
func laszipCLI(t *testing.T) string {
	t.Helper()
	bin, err := filepath.Abs(filepath.Join("out", "laszipcli"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	var failed []string
	for _, prefix := range []string{os.Getenv("LASZIP_PREFIX"), "/opt/homebrew", "/usr/local", "/usr"} {
		if prefix == "" {
			continue
		}
		include := filepath.Join(prefix, "include")
		if _, err := os.Stat(filepath.Join(include, "laszip", "laszip_api.h")); err != nil {
			continue
		}
		// LASzip 3.5's laszip_api.h includes laszip_common.h from its own directory.
		cmd := exec.Command("cc", "-O1", "-o", bin, filepath.Join("laszipcli", "laszipcli.c"),
			"-I"+include, "-I"+filepath.Join(include, "laszip"),
			"-L"+filepath.Join(prefix, "lib"), "-llaszip", "-Wl,-rpath,"+filepath.Join(prefix, "lib"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Logf("building laszipcli against %s: %v\n%s", prefix, err, out)
			failed = append(failed, prefix)
			continue
		}
		return bin
	}
	if len(failed) > 0 {
		t.Fatalf("laszipcli builds against none of the LASzips in %v: see above", failed)
	}
	t.Log("no system LASzip: the corpus will lack the chunk cases it writes")
	return ""
}

// generateCorpus runs corpus.py.
func generateCorpus(t *testing.T, dir string, seed int64) {
	t.Helper()
	args := []string{"-I", "corpus.py", dir, "--seed", fmt.Sprint(seed)}
	if cli := laszipCLI(t); cli != "" {
		args = append(args, "--laszipcli", cli)
	}
	if out, err := exec.Command(pythonPath(), args...).CombinedOutput(); err != nil {
		t.Fatalf("corpus.py: %v\n%s", err, out)
	}
}

// TestRecord re-records the corpus in testdata, with -copc.record.
func TestRecord(t *testing.T) {
	if !*recordFlag {
		t.Skip("use -copc.record to re-record the corpus")
	}
	if pythonPath() == "" {
		t.Fatal("recording needs COPC_PYTHON")
	}
	generateCorpus(t, filepath.Join("testdata", "corpus"), 0)
	var v map[string]any
	if err := pythonOracle(t).call("versions", nil, &v); err != nil {
		t.Fatal(err)
	}
	data, _ := json.MarshalIndent(v, "", "  ")
	if err := os.WriteFile(filepath.Join("testdata", "versions.json"), append(data, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestLiveCorpus generates a corpus of the same shape with new points and runs every
// check on it, the references live. They also read every file Go writes.
func TestLiveCorpus(t *testing.T) {
	o := pythonOracle(t)
	seed := *seedFlag
	if seed == 0 {
		seed = time.Now().UnixNano() & 0x7FFFFFFF
	}
	t.Logf("corpus seed %d (-copc.seed)", seed)
	dir := t.TempDir()
	generateCorpus(t, dir, seed)
	checkCorpus(t, dir)
	checkSelective(t, dir)
	checkQueries(t, dir)

	ctx := context.Background()
	store := zarr.NewLocalStoreReadOnly(dir)
	answers := loadAnswers(t, dir)
	written := t.TempDir()
	reads := 0
	checkWriteLAZ(t, dir, func(name string, data []byte) {
		path := filepath.Join(written, name)
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		_, p, err := readCorpusFile(ctx, store, name, las.All)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			return
		}
		a := answers[name]
		for _, backend := range []string{"laszip", "lazrs"} {
			var got struct {
				Points  uint64 `json:"points"`
				Records string `json:"records"`
			}
			if err := o.call("read_laspy", map[string]any{"path": path, "backend": backend}, &got); err != nil {
				t.Errorf("%s: %s refuses what Go wrote: %v", name, backend, err)
				continue
			}
			if got.Records != a.LASzipRead.Records {
				t.Errorf("%s: %s reads other records from what Go wrote", name, backend)
			}
			reads++
		}
		// PDAL's lazperf has no wave packets.
		if !las.HasWavePacket(p.Format) && p.Len() > 0 {
			var got struct {
				Count  int    `json:"count"`
				Digest string `json:"digest"`
			}
			if err := o.call("read_pdal", map[string]any{"path": path}, &got); err != nil {
				t.Errorf("%s: PDAL refuses what Go wrote: %v", name, err)
				return
			}
			if got.Count != p.Len() || got.Digest != rowsDigest(p) {
				t.Errorf("%s: PDAL reads other points from what Go wrote (%d of %d)", name, got.Count, p.Len())
			}
			reads++
		}
	})
	report("live", fmt.Sprintf("a new corpus (seed %d) read and written; the references read Go's files %d times, all the same", seed, reads))
}

// TestLiveVariableChunks has the references read variable chunks at random
// boundaries, which LASzip itself can't write.
func TestLiveVariableChunks(t *testing.T) {
	o := pythonOracle(t)
	ctx := context.Background()
	store := zarr.NewLocalStoreReadOnly(*corpusDir)
	rng := rand.New(rand.NewPCG(uint64(*seedFlag), 7))
	dir := t.TempDir()
	reads := 0
	for _, format := range []uint8{6, 7, 8, 9, 10} {
		name := fmt.Sprintf("pf%d_chunked.las", format)
		r, records, err := recordsOf(ctx, store, name)
		if err != nil {
			t.Fatal(err)
		}
		data, err := writeRandomChunks(rng, r.Header(), records)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, strings.TrimSuffix(name, ".las")+".laz")
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		for _, backend := range []string{"laszip", "lazrs"} {
			var got struct {
				Records string `json:"records"`
			}
			if err := o.call("read_laspy", map[string]any{"path": path, "backend": backend}, &got); err != nil {
				t.Errorf("%s: %s refuses it: %v", name, backend, err)
				continue
			}
			if got.Records != digest(records) {
				t.Errorf("%s: %s reads other records", name, backend)
			}
			reads++
		}
	}
	report("live variable chunks", fmt.Sprintf("%d reads of random chunk boundaries by LASzip and lazrs", reads))
}
