package rag

import (
	"fmt"
	"strings"
)

type Document struct {
	ID              string   `json:"id"`
	Version         string   `json:"version"`
	TenantID        string   `json:"tenant_id"`
	AllowedSubjects []string `json:"allowed_subjects,omitempty"`
	Title           string   `json:"title"`
	Content         string   `json:"content"`
}

type Chunk struct {
	DocumentID      string
	Version         string
	Section         string
	ChunkID         string
	TenantID        string
	AllowedSubjects []string
	Text            string
	Embedding       []float32
}

func chunkDocument(document Document, maxRunes int) ([]Chunk, error) {
	if document.ID == "" || document.Version == "" || document.TenantID == "" || document.Title == "" {
		return nil, fmt.Errorf("document ID, version, tenant and title are required")
	}
	if maxRunes <= 0 {
		maxRunes = 500
	}
	section := "概述"
	paragraphs := make(map[string][]string)
	var current strings.Builder
	flush := func() {
		text := strings.TrimSpace(current.String())
		if text != "" {
			paragraphs[section] = append(paragraphs[section], text)
		}
		current.Reset()
	}
	var order []string
	seenSection := map[string]bool{section: true}
	order = append(order, section)
	for _, line := range strings.Split(document.Content, string(rune(10))) {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			flush()
			section = strings.TrimSpace(strings.TrimLeft(trimmed, "#"))
			if section == "" {
				section = "未命名章节"
			}
			if !seenSection[section] {
				order = append(order, section)
				seenSection[section] = true
			}
			continue
		}
		if trimmed == "" {
			flush()
			continue
		}
		current.WriteString(trimmed)
		current.WriteByte(10)
	}
	flush()

	var chunks []Chunk
	index := 0
	for _, sectionName := range order {
		for _, paragraph := range paragraphs[sectionName] {
			for _, part := range splitRunes(paragraph, maxRunes) {
				chunks = append(chunks, Chunk{
					DocumentID: document.ID, Version: document.Version, Section: sectionName,
					ChunkID:  fmt.Sprintf("%s:%s:%04d", document.ID, document.Version, index),
					TenantID: document.TenantID, AllowedSubjects: append([]string(nil), document.AllowedSubjects...),
					Text: document.Title + string(rune(10)) + sectionName + string(rune(10)) + part,
				})
				index++
			}
		}
	}
	if len(chunks) == 0 {
		return nil, fmt.Errorf("document %s has no content", document.ID)
	}
	return chunks, nil
}

func splitRunes(text string, limit int) []string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) <= limit {
		return []string{string(runes)}
	}
	var parts []string
	for start := 0; start < len(runes); {
		end := min(start+limit, len(runes))
		parts = append(parts, string(runes[start:end]))
		start = end
	}
	return parts
}
