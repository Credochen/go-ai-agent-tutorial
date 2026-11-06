package rag

import (
	"encoding/json"
	"fmt"
	"os"
)

type Question struct {
	Query      string `json:"query"`
	DocumentID string `json:"document_id"`
}

type Corpus struct {
	Documents []Document `json:"documents"`
	Questions []Question `json:"questions"`
}

func LoadCorpus(path string) (Corpus, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return Corpus{}, fmt.Errorf("read corpus: %w", err)
	}
	var corpus Corpus
	if err := json.Unmarshal(body, &corpus); err != nil {
		return Corpus{}, fmt.Errorf("decode corpus: %w", err)
	}
	return corpus, nil
}
