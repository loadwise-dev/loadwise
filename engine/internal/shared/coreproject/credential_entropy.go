// Port of lib/security/credential-entropy.ts.
package coreproject

import (
	"math"

	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// ShannonEntropy is shannonEntropy.
func ShannonEntropy(value string) float64 {
	// A Map iterates in insertion order, which fixes the order the terms are summed in.
	counts := map[rune]int{}
	var characters []rune
	for _, character := range value {
		if _, seen := counts[character]; !seen {
			characters = append(characters, character)
		}
		counts[character]++
	}
	length := float64(tsx.UTF16Len(value))
	entropy := 0.0
	for _, character := range characters {
		probability := float64(counts[character]) / length
		// The explicit conversion keeps the multiplication from being fused into the subtraction.
		entropy -= float64(probability * math.Log2(probability))
	}
	return entropy
}
