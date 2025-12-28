package embedded

import "embed"

// Specs contains the embedded HPE ProLiant specification documents
//
//go:embed specs/*.md
var Specs embed.FS

// Prompts contains the embedded LLM prompt templates
//
//go:embed prompts/*.tmpl
var Prompts embed.FS

// Web contains the embedded web UI assets
//
//go:embed web/*
var Web embed.FS
