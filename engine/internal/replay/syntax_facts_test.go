package replay

import (
	"bytes"
	"testing"
	"time"
)

func TestPreviousFactsOnlyOnManifestMiss(t *testing.T) {
	sim := newSimulation(t)
	sim.facts = []byte{0, 1, 255}
	read := sim.typicalCheck()
	sim.mustStore(read)
	hit := Begin(sim.check)
	hit.Cancel()
	if hit.Stored() == nil || hit.PreviousFacts() != nil {
		t.Fatal("unchanged inputs should replay only the stored result")
	}

	sim.write("src/app.js", "export const changed = true;\n")
	miss := Begin(sim.check)
	miss.Cancel()
	if miss.Stored() != nil || !bytes.Equal(miss.PreviousFacts(), sim.facts) {
		t.Fatal("changed inputs should expose only the previous syntax facts")
	}
	if miss.facts != nil {
		t.Fatal("the next result would inherit stale facts")
	}
	sim.restamp(time.Now().Add(-2 * maxAge))
	expired := Begin(sim.check)
	expired.Cancel()
	if expired == nil || expired.Stored() != nil || expired.PreviousFacts() != nil {
		t.Fatal("an expired entry should provide neither results nor facts")
	}
}

func TestDecodedFactsDoNotRetainEntryBuffer(t *testing.T) {
	stored := &entry{outcome: Outcome{Stdout: "report"}, facts: []byte{7, 8, 9}}
	buffer := stored.encode()
	decoded, err := decodeEntry(buffer)
	if err != nil {
		t.Fatal(err)
	}
	clear(buffer)
	if !bytes.Equal(decoded.facts, stored.facts) {
		t.Fatal("decoded facts still alias the encoded entry")
	}
}

func TestSyntaxFactsSnapshotAndBounds(t *testing.T) {
	var disabled *Attempt
	disabled.SetFacts([]byte{1})
	if disabled.PreviousFacts() != nil {
		t.Fatal("disabled replay returned facts")
	}

	attempt := &Attempt{}
	payload := []byte{7}
	attempt.SetFacts(payload)
	payload[0] = 8
	if !bytes.Equal(attempt.facts, []byte{7}) {
		t.Fatal("SetFacts retained the caller's buffer")
	}
	attempt.SetFacts(make([]byte, maxFactsBytes+1))
	if attempt.facts != nil {
		t.Fatal("oversized facts were retained")
	}

	stored := &entry{outcome: Outcome{Stdout: "report"}}
	empty := stored.encode()
	stored.facts = []byte{7}
	withFacts := stored.encode()
	withFacts[len(withFacts)-1] ^= 1
	if _, err := decodeEntry(withFacts); err != errCorrupt {
		t.Fatal("damaged facts escaped the entry checksum")
	}
	// Simulate an entry exactly at the cutoff without allocating the report.
	sizing := encoder{size: maxEntryBytes - int64(len(empty)-entryHeaderSize)}
	stored.encodeBody(&sizing)
	if sizing.size != maxEntryBytes {
		t.Fatal("optional facts displaced a report at the size limit")
	}
	stored.facts = make([]byte, maxFactsBytes+1)
	if !bytes.Equal(stored.encode(), empty) {
		t.Fatal("oversized facts changed the encoded report")
	}
}
