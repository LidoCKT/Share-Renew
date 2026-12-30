package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/LidoCKT/Share-Renew/internal/provider"
	"github.com/LidoCKT/Share-Renew/internal/store"
)

type jsonRenewOutput struct {
	OK          bool                `json:"ok"`
	Platform    string              `json:"platform"`
	OriginalURL string              `json:"original_url"`
	URL         string              `json:"url,omitempty"`
	Name        string              `json:"name,omitempty"`
	Size        string              `json:"size,omitempty"`
	DelKey      string              `json:"delkey,omitempty"`
	Title       string              `json:"title,omitempty"`
	Lifetime    int                 `json:"lifetime"`
	TransferID  string              `json:"transfer_id,omitempty"`
	Items       []store.RenewedItem `json:"items"`
}

type jsonErrorOutput struct {
	OK          bool   `json:"ok"`
	Platform    string `json:"platform,omitempty"`
	OriginalURL string `json:"original_url,omitempty"`
	Error       string `json:"error"`
}

type jsonVersionOutput struct {
	OK      bool   `json:"ok"`
	Version string `json:"version"`
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func printOutcomeJSON(w io.Writer, targetURL string, outcome *provider.RenewOutcome) error {
	items := outcome.Items
	if items == nil {
		items = []store.RenewedItem{}
	}
	out := jsonRenewOutput{
		OK:          true,
		Platform:    outcome.Platform,
		OriginalURL: targetURL,
		Title:       outcome.Title,
		Lifetime:    outcome.Lifetime,
		TransferID:  outcome.TransferID,
		Items:       items,
	}
	if len(items) > 0 {
		out.URL = items[0].URL
		out.Name = items[0].Name
		out.Size = items[0].Size
		out.DelKey = items[0].DelKey
	}
	return writeJSON(w, out)
}

func printErrorJSON(w io.Writer, platform, targetURL string, err error) error {
	return writeJSON(w, jsonErrorOutput{
		OK:          false,
		Platform:    platform,
		OriginalURL: targetURL,
		Error:       err.Error(),
	})
}

func printVersionJSON(w io.Writer, ver string) error {
	return writeJSON(w, jsonVersionOutput{
		OK:      true,
		Version: ver,
	})
}

func printOutcome(targetURL string, outcome *provider.RenewOutcome) {
	fmt.Println("\n" + strings.Repeat("=", 60))
	if outcome.Lifetime == 0 {
		fmt.Println("续期完成!（有效期: 服务端默认）")
	} else {
		fmt.Printf("续期完成!（有效期 %d 天）\n", outcome.Lifetime)
	}
	fmt.Println(strings.Repeat("=", 60))
	fmt.Printf("原链接: %s\n\n", targetURL)
	for i, r := range outcome.Items {
		sizePart := ""
		if r.Size != "" {
			sizePart = fmt.Sprintf("  (%s)", r.Size)
		}
		fmt.Printf("结果 %d: %s%s\n", i+1, r.Name, sizePart)
		fmt.Printf("  新链接: %s\n", r.URL)
		if r.DelKey != "" {
			fmt.Printf("  删除码: %s\n", r.DelKey)
		}
		fmt.Println()
	}
}
