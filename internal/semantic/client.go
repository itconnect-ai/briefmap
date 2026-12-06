package semantic

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
)

// Client calls a local Ollama or OpenAI-compatible embedding HTTP endpoint.
type Client struct {
	Provider   string // "ollama" or "openai"
	Endpoint   string
	Model      string
	APIKey     string
	HTTPClient *http.Client
}

// NewClient constructs a semantic embedding client from provider parameters.
func NewClient(provider, endpoint, model, apiKeyEnv string, timeout time.Duration) *Client {
	p := strings.ToLower(strings.TrimSpace(provider))
	if p == "" {
		p = "ollama"
	}
	ep := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if ep == "" {
		if p == "openai" {
			ep = "https://api.openai.com"
		} else {
			ep = "http://127.0.0.1:11434"
		}
	}
	if model == "" {
		if p == "openai" {
			model = "text-embedding-3-small"
		} else {
			model = "nomic-embed-text"
		}
	}
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	key := ""
	if apiKeyEnv != "" {
		key = os.Getenv(apiKeyEnv)
	}
	return &Client{
		Provider:   p,
		Endpoint:   ep,
		Model:      model,
		APIKey:     key,
		HTTPClient: &http.Client{Timeout: timeout},
	}
}

// EmbedBatch returns L2-normalized float32 embeddings for each input string.
func (c *Client) EmbedBatch(ctx context.Context, inputs []string) ([][]float32, error) {
	if len(inputs) == 0 {
		return nil, nil
	}
	switch c.Provider {
	case "ollama":
		return c.embedOllama(ctx, inputs)
	case "openai", "openai-compatible":
		return c.embedOpenAI(ctx, inputs)
	default:
		return nil, fmt.Errorf("unsupported semantic provider %q (expected ollama or openai)", c.Provider)
	}
}

func (c *Client) embedOllama(ctx context.Context, inputs []string) ([][]float32, error) {
	payload, _ := json.Marshal(map[string]any{
		"model": c.Model,
		"input": inputs,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Endpoint+"/api/embed", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ollama embed request failed (%s): %w", c.Endpoint, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		// Older Ollama fallback (/api/embeddings, single input per request)
		return c.embedOllamaLegacy(ctx, inputs)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ollama /api/embed HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed struct {
		Embeddings [][]float32 `json:"embeddings"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode ollama response: %w", err)
	}
	if len(parsed.Embeddings) != len(inputs) {
		return nil, fmt.Errorf("ollama returned %d embeddings for %d inputs", len(parsed.Embeddings), len(inputs))
	}
	for i := range parsed.Embeddings {
		Normalize(parsed.Embeddings[i])
	}
	return parsed.Embeddings, nil
}

func (c *Client) embedOllamaLegacy(ctx context.Context, inputs []string) ([][]float32, error) {
	out := make([][]float32, 0, len(inputs))
	for _, inp := range inputs {
		payload, _ := json.Marshal(map[string]any{
			"model":  c.Model,
			"prompt": inp,
		})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Endpoint+"/api/embeddings", bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := c.HTTPClient.Do(req)
		if err != nil {
			return nil, err
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("ollama /api/embeddings HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		var parsed struct {
			Embedding []float32 `json:"embedding"`
		}
		if err := json.Unmarshal(body, &parsed); err != nil {
			return nil, err
		}
		Normalize(parsed.Embedding)
		out = append(out, parsed.Embedding)
	}
	return out, nil
}

func (c *Client) embedOpenAI(ctx context.Context, inputs []string) ([][]float32, error) {
	payload, _ := json.Marshal(map[string]any{
		"model": c.Model,
		"input": inputs,
	})
	url := c.Endpoint + "/v1/embeddings"
	if strings.HasSuffix(c.Endpoint, "/v1") {
		url = c.Endpoint + "/embeddings"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("openai-compatible embed request failed (%s): %w", url, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("embeddings HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode embeddings response: %w", err)
	}
	if len(parsed.Data) != len(inputs) {
		return nil, fmt.Errorf("embeddings API returned %d items for %d inputs", len(parsed.Data), len(inputs))
	}
	sort.Slice(parsed.Data, func(i, j int) bool { return parsed.Data[i].Index < parsed.Data[j].Index })
	out := make([][]float32, len(parsed.Data))
	for i, d := range parsed.Data {
		Normalize(d.Embedding)
		out[i] = d.Embedding
	}
	return out, nil
}

// Normalize L2-normalizes v in place so cosine similarity equals dot product.
func Normalize(v []float32) {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum == 0 {
		return
	}
	inv := float32(1.0 / math.Sqrt(sum))
	for i := range v {
		v[i] *= inv
	}
}

// EncodeVec packs a float32 slice into little-endian bytes for compact SQLite BLOB storage.
func EncodeVec(v []float32) []byte {
	b := make([]byte, len(v)*4)
	for i, x := range v {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(x))
	}
	return b
}

// DotBytes computes the dot product between L2-normalized query vector q and a packed little-endian float32 BLOB
// with zero heap allocations.
func DotBytes(q []float32, blob []byte) float32 {
	if len(blob) != len(q)*4 || len(q) == 0 {
		return 0
	}
	var sum float32
	i := 0
	n := len(q)
	for ; i+3 < n; i += 4 {
		o := i * 4
		v0 := math.Float32frombits(binary.LittleEndian.Uint32(blob[o : o+4]))
		v1 := math.Float32frombits(binary.LittleEndian.Uint32(blob[o+4 : o+8]))
		v2 := math.Float32frombits(binary.LittleEndian.Uint32(blob[o+8 : o+12]))
		v3 := math.Float32frombits(binary.LittleEndian.Uint32(blob[o+12 : o+16]))
		sum += q[i]*v0 + q[i+1]*v1 + q[i+2]*v2 + q[i+3]*v3
	}
	for ; i < n; i++ {
		o := i * 4
		sum += q[i] * math.Float32frombits(binary.LittleEndian.Uint32(blob[o:o+4]))
	}
	return sum
}
