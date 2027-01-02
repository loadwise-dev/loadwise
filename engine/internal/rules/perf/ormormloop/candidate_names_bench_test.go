package ormormloop

import "testing"

func BenchmarkOrmCandidateName(b *testing.B) {
	for _, sample := range []struct {
		label string
		names []string
	}{
		{"unrelated", []string{"map", "push", "includes", "forEach", "toString", "reduce", "has", "split"}},
		{"candidates", []string{"getMany", "find", "get", "whereIn", "maxTimeMS", "maybeSingle", "send", "insertOne"}},
		{"mixed", []string{"map", "get", "push", "forEach", "split", "find", "includes", "toString"}},
	} {
		b.Run(sample.label, func(b *testing.B) {
			b.ReportAllocs()
			index, hits := 0, 0
			for b.Loop() {
				if isCandidateName(sample.names[index]) {
					hits++
				}
				index++
				if index == len(sample.names) {
					index = 0
				}
			}
			b.ReportMetric(float64(hits)/float64(b.N), "hits/op")
		})
	}
}
