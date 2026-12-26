package yamlkit

import "testing"

func TestParserBuildsABlockMapWithOffsetsInUTF16Units(t *testing.T) {
	counter := &LineCounter{}
	tokens := ParseAll("k\U0001F600: 1\nb: 2\n", counter.AddNewLine)
	if len(tokens) != 1 || tokens[0].Type != TypeDocument {
		t.Fatalf("want one document, got %d tokens", len(tokens))
	}
	blockMap := tokens[0].Value
	if blockMap == nil || blockMap.Type != TypeBlockMap || len(blockMap.Items) != 2 {
		t.Fatalf("want a block map of two items, got %+v", blockMap)
	}
	second := blockMap.Items[1]
	if second.Key == nil || second.Key.Source != "b" || second.Key.Offset != 7 {
		t.Fatalf("second key %+v, want source b at UTF-16 offset 7", second.Key)
	}
	if want := []int{0, 7, 12}; len(counter.LineStarts) != 3 || counter.LineStarts[1] != want[1] || counter.LineStarts[2] != want[2] {
		t.Fatalf("line starts %v, want %v", counter.LineStarts, want)
	}
}

func TestParserReportsAnUnexpectedBlockSequenceOnTheKeyLine(t *testing.T) {
	tokens := ParseAll("a: - b\n", nil)
	found := false
	var visit func(token *Token)
	visit = func(token *Token) {
		if token == nil {
			return
		}
		if token.Type == TypeError && token.Message == "Unexpected block-seq-ind on same line with key" {
			found = true
		}
		visit(token.Value)
		for _, item := range token.Items {
			visit(item.Key)
			visit(item.Value)
		}
	}
	for _, token := range tokens {
		visit(token)
	}
	if !found {
		t.Fatal("no block-seq-ind error token")
	}
}

func TestParserFlowSequencePairsLoseTheirSeparator(t *testing.T) {
	tokens := ParseAll("[a, b]\n", nil)
	collection := tokens[0].Value
	if collection.Type != TypeFlowCollection || collection.FlowStart.Type != TypeFlowSeqStart || len(collection.Items) != 2 {
		t.Fatalf("flow collection %+v", collection)
	}
	for _, item := range collection.Items {
		if item.Sep != nil || item.HasKey {
			t.Fatalf("item still has key or sep: %+v", item)
		}
	}
}
