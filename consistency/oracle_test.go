package consistency

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"
)

// oracle is a running consistency/oracle.py.
type oracle struct {
	mu  sync.Mutex
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bufio.Reader
}

var (
	oracleOnce sync.Once
	theOracle  *oracle
	oracleErr  error
)

// pythonPath returns the interpreter COPC_PYTHON names, absolute, or "".
func pythonPath() string {
	py := os.Getenv("COPC_PYTHON")
	if py != "" && !filepath.IsAbs(py) {
		if abs, err := filepath.Abs(filepath.Join("..", py)); err == nil {
			if _, err := os.Stat(abs); err == nil {
				return abs
			}
		}
	}
	return py
}

// pythonOracle returns the shared oracle, skipping the test if COPC_PYTHON does
// not name an interpreter.
func pythonOracle(t testing.TB) *oracle {
	t.Helper()
	py := pythonPath()
	if py == "" {
		t.Skip("set COPC_PYTHON to a Python with the oracle's packages (see consistency/README.md) to run")
	}
	oracleOnce.Do(func() {
		cmd := exec.Command(py, "-I", "oracle.py")
		cmd.Stderr = os.Stderr
		in, err := cmd.StdinPipe()
		if err != nil {
			oracleErr = err
			return
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			oracleErr = err
			return
		}
		if err := cmd.Start(); err != nil {
			oracleErr = err
			return
		}
		theOracle = &oracle{cmd: cmd, in: in, out: bufio.NewReaderSize(out, 1<<20)}
	})
	if oracleErr != nil {
		t.Fatalf("starting the oracle: %v", oracleErr)
	}
	return theOracle
}

// pyError is an exception raised in the oracle.
type pyError struct {
	Message string `json:"error"`
	Type    string `json:"type"`
	Trace   string `json:"trace"`
}

func (e *pyError) Error() string { return "python: " + e.Message }

// call runs one operation; result receives the "ok" value.
func (o *oracle) call(op string, req map[string]any, result any) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if req == nil {
		req = map[string]any{}
	}
	req["op"] = op
	line, err := json.Marshal(req)
	if err != nil {
		return err
	}
	if _, err := o.in.Write(append(line, '\n')); err != nil {
		return err
	}
	resp, err := o.out.ReadBytes('\n')
	if err != nil {
		return fmt.Errorf("oracle: %w", err)
	}
	var r struct {
		OK json.RawMessage `json:"ok"`
		pyError
	}
	if err := json.Unmarshal(resp, &r); err != nil {
		return fmt.Errorf("oracle: bad response %q: %w", resp, err)
	}
	if r.Message != "" {
		return &r.pyError
	}
	if result != nil {
		return json.Unmarshal(r.OK, result)
	}
	return nil
}

// closeOracle stops the oracle if a test started it.
func closeOracle() {
	if theOracle != nil {
		theOracle.call("exit", nil, nil)
		theOracle.in.Close()
		theOracle.cmd.Wait()
	}
}

// TestOracleVersions logs the versions the comparison ran against, and those that
// differ from the ones that made the recordings, which may explain a failure.
func TestOracleVersions(t *testing.T) {
	o := pythonOracle(t)
	var v map[string]string
	if err := o.call("versions", nil, &v); err != nil {
		t.Fatal(err)
	}
	t.Logf("comparing against %v", v)
	raw, err := os.ReadFile(filepath.Join("testdata", "versions.json"))
	if err != nil {
		t.Fatal(err)
	}
	var recorded map[string]string
	if err := json.Unmarshal(raw, &recorded); err != nil {
		t.Fatal(err)
	}
	for _, name := range slices.Sorted(maps.Keys(v)) {
		if was, ok := recorded[name]; ok && was != "?" && was != v[name] {
			t.Logf("%s is %s here, and was %s for the recordings", name, v[name], was)
		}
	}
}
