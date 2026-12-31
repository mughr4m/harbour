// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

//go:build unix

package engine

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mughr4m/harbour/internal/guest"
)

func TestReadImage(t *testing.T) {
	const text = `[{"configuration": {"descriptor": {"digest": "sha256:all"}}, "variants": [
		{"digest": "sha256:one", "config": {"architecture": "amd64", "os": "linux", "config": {"Env": ["A=1"]}}},
		{"digest": "sha256:note", "config": {"architecture": "unknown", "os": "unknown"}},
		{"digest": "sha256:two", "config": {"architecture": "arm64", "os": "linux", "config": {"Env": ["B=2=3"]}}}]}]`
	image, err := readImage("x", "arm64", []byte(text))
	if err != nil || image.Checksum != "sha256:all" || image.Part != "sha256:two" || image.Processor != "arm64" || len(image.Env) != 1 || image.Env["B"] != "2=3" {
		t.Errorf("%+v %v", image, err)
	}
	if !image.Has("sha256:all") || !image.Has("sha256:two") || image.Has("sha256:one") || image.Has("") {
		t.Error("only the whole image and the used part belong to it")
	}
	_, err = readImage("x", "riscv64", []byte(text))
	var wrong *ProcessorError
	if !errors.As(err, &wrong) || !slices.Equal(wrong.Has, []string{"amd64", "arm64"}) {
		t.Errorf("%v", err)
	}
	if _, err := readImage("x", "arm64", []byte(`[]`)); err == nil {
		t.Error("an answer without an image")
	}
}

// registry is a small image registry on this computer.
type registry struct {
	mu    sync.Mutex
	files map[string][]byte // By their checksum or tag.
	kinds map[string]string
}

func (r *registry) ServeHTTP(out http.ResponseWriter, in *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	name := in.URL.Path[strings.LastIndex(in.URL.Path, "/")+1:]
	data, ok := r.files[name]
	if in.URL.Path == "/v2/" {
		return
	}
	if !ok {
		http.NotFound(out, in)
		return
	}
	out.Header().Set("Content-Type", r.kinds[name])
	out.Header().Set("Content-Length", strconv.Itoa(len(data)))
	out.Header().Set("Docker-Content-Digest", digest(data))
	if in.Method != http.MethodHead {
		_, _ = out.Write(data)
	}
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (r *registry) add(kind string, data []byte) map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.files[digest(data)], r.kinds[digest(data)] = data, kind
	return map[string]any{"mediaType": kind, "digest": digest(data), "size": len(data)}
}

// publish gives a tag to an image with one file, and returns the checksums of the
// image and of its only layer.
func (r *registry) publish(t *testing.T, tag, processor, text string) (image, layer string) {
	t.Helper()
	encode := func(value any) []byte {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	var plain, packed bytes.Buffer
	archive := tar.NewWriter(&plain)
	_ = archive.WriteHeader(&tar.Header{Name: "marker", Mode: 0o644, Size: int64(len(text)), Typeflag: tar.TypeReg})
	_, _ = archive.Write([]byte(text))
	_ = archive.Close()
	zip := gzip.NewWriter(&packed)
	_, _ = zip.Write(plain.Bytes())
	_ = zip.Close()
	const kind = "application/vnd.oci.image."
	content := r.add(kind+"layer.v1.tar+gzip", packed.Bytes())
	config := r.add(kind+"config.v1+json", encode(map[string]any{
		"architecture": processor, "os": "linux", "config": map[string]any{"Env": []string{"PATH=/bin"}},
		"rootfs": map[string]any{"type": "layers", "diff_ids": []string{digest(plain.Bytes())}},
	}))
	manifest := r.add(kind+"manifest.v1+json", encode(map[string]any{"schemaVersion": 2, "mediaType": kind + "manifest.v1+json", "config": config, "layers": []any{content}}))
	manifest["platform"] = map[string]any{"architecture": processor, "os": "linux"}
	index := encode(map[string]any{"schemaVersion": 2, "mediaType": kind + "index.v1+json", "manifests": []any{manifest}})
	image = r.add(kind+"index.v1+json", index)["digest"].(string)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.files[tag], r.kinds[tag] = index, kind+"index.v1+json"
	return image, content["digest"].(string)
}

// These are the promises of a lock file that depend on the engine: the checksum
// decides about the content, other content is refused, and a saved image needs no
// registry.
func TestVMImagesByChecksum(t *testing.T) {
	if os.Getenv("HARBOUR_VM_TESTS") == "" {
		t.Skip("set HARBOUR_VM_TESTS=1 to start real virtual machines")
	}
	sockets, err := os.MkdirTemp("/tmp", "hb") // The path of a channel must be short.
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(sockets) })
	a, err := NewApple(sockets)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	if err := a.Prepare(ctx); err != nil {
		t.Fatal(err)
	}
	helper, err := guest.Install(filepath.Join(sockets, "helper"))
	if err != nil {
		t.Fatal(err)
	}

	r := &registry{files: map[string][]byte{}, kinds: map[string]string{}}
	server := httptest.NewServer(r)
	defer server.Close()
	// The name is new for each test, so an earlier one cannot help.
	name := strings.TrimPrefix(server.URL, "http://") + "/harbour-test/" + strconv.FormatInt(time.Now().UnixNano(), 36)
	var names []string
	pull := func(image string) error {
		names = append(names, image)
		_, err := a.run(ctx, "image", "pull", "--scheme", "http", "--progress", "none", "--platform", "linux/"+runtime.GOARCH, image)
		return err
	}
	t.Cleanup(func() {
		for _, image := range names {
			_, _ = a.run(context.Background(), "image", "delete", image) // Some were refused.
		}
	})

	first, _ := r.publish(t, "tag", runtime.GOARCH, "first")
	if err := pull(name + ":tag@" + first); err != nil {
		t.Fatal(err)
	}
	second, _ := r.publish(t, "tag", runtime.GOARCH, "second")
	if err := pull(name + ":tag"); err != nil {
		t.Fatal(err)
	}
	if moved, err := a.Image(ctx, name+":tag"); err != nil || moved.Checksum != second {
		t.Fatalf("the tag did not move: %+v %v", moved, err)
	}

	_, layer := r.publish(t, "changed", runtime.GOARCH, "third")
	r.mu.Lock()
	r.files[layer] = append([]byte{}, r.files[layer]...)
	r.files[layer][len(r.files[layer])-1] ^= 1
	r.mu.Unlock()
	if err := pull(name + ":changed"); err == nil {
		t.Error("a changed layer was accepted")
	} else {
		t.Logf("a changed layer: %v", err)
	}
	fourth, _ := r.publish(t, "swapped", runtime.GOARCH, "fourth")
	r.mu.Lock()
	r.files[fourth] = r.files[second]
	r.mu.Unlock()
	if err := pull(name + "@" + fourth); err == nil {
		image, err := a.Image(ctx, name+"@"+fourth)
		if err == nil && image.Has(fourth) {
			t.Error("other content has the wanted checksum")
		}
		t.Logf("the engine took an image with another checksum, and the comparison sees it: %+v %v", image, err)
	} else {
		t.Logf("a swapped image: %v", err)
	}

	other := "amd64"
	if runtime.GOARCH == other {
		other = "arm64"
	}
	r.publish(t, "other", other, "fifth")
	pulled := pull(name + ":other")
	_, err = a.Image(ctx, name+":other")
	var wrong *ProcessorError
	if pulled == nil || !errors.As(err, &wrong) {
		t.Errorf("an image for another processor: %v, %v", pulled, err)
	}

	// A tag can also lead to an image for one processor, without a list of all of
	// them. The registry then knows only the checksum of this part.
	r.publish(t, "one", runtime.GOARCH, "sixth")
	r.mu.Lock()
	var index struct{ Manifests []struct{ Digest string } }
	if err := json.Unmarshal(r.files["one"], &index); err != nil {
		t.Fatal(err)
	}
	part := index.Manifests[0].Digest
	r.files["one"], r.kinds["one"] = r.files[part], r.kinds[part]
	r.mu.Unlock()
	if err := errors.Join(pull(name+":one"), pull(name+"@"+part)); err != nil {
		t.Error(err)
	}
	for _, image := range []string{name + ":one", name + "@" + part} {
		if one, err := a.Image(ctx, image); err != nil || one.Part != part || !one.Has(part) {
			t.Errorf("%s: %+v %v", image, one, err)
		} else if one.Checksum != part && pull(name+"@"+one.Checksum) == nil {
			t.Errorf("the registry knows the checksum that the engine made up, %s", one.Checksum)
		}
	}

	server.Close()
	for image, want := range map[string]string{name + ":tag@" + first: "first", name + ":tag": "second"} {
		machine, err := a.Start(ctx, Spec{ID: "20260101-000000-" + digest([]byte(image))[7:13], Image: image, CPUs: 1, Memory: 1 << 30, Time: time.Minute, Helper: helper})
		if err != nil {
			t.Errorf("%s without its registry: %v", image, err)
			continue
		}
		var out bytes.Buffer
		if code, err := machine.Exec(ctx, Command{Args: []string{HelperPath, "output", "/marker"}, Stdout: &out}); code != 0 || err != nil || out.String() != want {
			t.Errorf("%s: %q instead of %q (%d, %v)", image, &out, want, code, err)
		}
		if err := machine.Destroy(ctx); err != nil {
			t.Error(err)
		}
	}
}
