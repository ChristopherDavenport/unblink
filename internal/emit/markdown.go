// Package emit serializes reduced content into the representation an AI agent
// consumes. For v1 that is Markdown produced from the sanitized article HTML,
// plus a compact outline for orientation.
package emit

import (
	"fmt"
	"strings"

	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/base"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/commonmark"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/table"

	"github.com/ChristopherDavenport/unblink/internal/page"
)

// Tables are rendered as GFM tables (the table plugin): header row, one line per
// row, cells delimited — where they used to be written as one run of cell text
// ("AttributeDescription hx-getIssues a GET request…"). Padding is minimal, since
// column alignment costs tokens and means nothing to a model. The plugin declines
// a table it cannot express as one — role="presentation", or a cell holding
// several lines (paragraphs, a list, a <br>) — and that table falls back to its
// rows as paragraphs, with reduce keeping the cells apart
// (dom.SeparateInlineSiblings).
//
// mdConverter is built once and shared — the same plugin set the v2
// ConvertString convenience wrapper constructs per call. A Converter is
// documented safe for concurrent use (internally mutex-guarded); per-call
// options like WithDomain are passed to ConvertString, not baked in here.
var mdConverter = converter.NewConverter(
	converter.WithPlugins(base.NewBasePlugin(),
		// Keep the blank line between lists without inserting an HTML comment.
		commonmark.NewCommonmarkPlugin(commonmark.WithListEndComment(false)),
		table.NewTablePlugin(
			table.WithSkipEmptyRows(true),
			table.WithCellPaddingBehavior(table.CellPaddingBehaviorMinimal),
		),
		literalText{}, capLinkTitles{}),
)

// Markdown converts p.Article's sanitized content to Markdown and stores it in
// p.Markdown. The article title, when present, is prepended as a top-level
// heading. The page origin is passed as a base domain so any still-relative
// links resolve to absolute URLs.
func Markdown(p *page.Page) error {
	if p.Article == nil {
		return fmt.Errorf("emit: page has no reduced article")
	}

	var opts []converter.ConvertOptionFunc
	if p.FinalURL != nil && p.FinalURL.Host != "" {
		opts = append(opts, converter.WithDomain(p.FinalURL.Scheme+"://"+p.FinalURL.Host))
	}

	body, err := mdConverter.ConvertString(p.Article.ContentHTML, opts...)
	if err != nil {
		return fmt.Errorf("emit: convert to markdown: %w", err)
	}
	body = strings.TrimSpace(body)

	var b strings.Builder
	if title := strings.TrimSpace(p.Article.Title); title != "" {
		b.WriteString("# ")
		b.WriteString(escapeInline(title))
		b.WriteString("\n\n")
	}
	b.WriteString(body)
	b.WriteString("\n")
	p.Markdown = b.String()
	return nil
}

// Outline renders a compact table of contents from p.Meta.Headings, indented by
// heading depth relative to the shallowest heading on the page.
func Outline(p *page.Page) string {
	if len(p.Meta.Headings) == 0 {
		return ""
	}
	minLevel := 6
	for _, h := range p.Meta.Headings {
		if h.Level < minLevel {
			minLevel = h.Level
		}
	}
	var b strings.Builder
	for _, h := range p.Meta.Headings {
		text := strings.TrimSpace(h.Text)
		if text == "" {
			continue
		}
		indent := strings.Repeat("  ", h.Level-minLevel)
		b.WriteString(indent)
		b.WriteString("- ")
		b.WriteString(text)
		b.WriteByte('\n')
	}
	return b.String()
}
