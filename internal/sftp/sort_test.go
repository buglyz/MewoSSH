package sftp

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
)

func TestEntryOrder(t *testing.T) {
	files := []FileEntry{{Name: "Z"}, {Name: "a"}, {Name: "A"}, {Name: "中"}, {Name: "dir", IsDir: true}, {Name: "..", IsParent: true, IsDir: true}, {Name: "Bar", IsDir: true}}
	sortEntries(files)
	for i, name := range []string{"..", "Bar", "dir", "a", "A", "Z", "中"} {
		if files[i].Name != name {
			t.Fatalf("row %d: %q; want %q", i, files[i].Name, name)
		}
	}
}

func BenchmarkSortLargeDirectory(b *testing.B) {
	entries := make([]FileEntry, 10000)
	for i := range entries {
		entries[i].Name = fmt.Sprintf("Service-AP-%06d.log", i)
	}
	rng := rand.New(rand.NewPCG(0, 1))
	rng.Shuffle(len(entries), func(i, j int) { entries[i], entries[j] = entries[j], entries[i] })
	b.ReportAllocs()
	for b.Loop() {
		sortEntries(slices.Clone(entries))
	}
}
