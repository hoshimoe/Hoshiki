package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/hoshimoe/hoshiki/internal/store"
	"github.com/hoshimoe/hoshiki/internal/web"
)

type entryFlags struct {
	web.EntryOperation
	input                   string
	revisionSet, publishSet bool
}

func (f *entryFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&f.ID, "id", "", "entry ID")
	fs.StringVar(&f.Input.Slug, "slug", "", "entry slug")
	fs.StringVar(&f.Input.Kind, "kind", "", "post or page")
	fs.Int64Var(&f.Revision, "revision", 0, "expected revision (defaults to current)")
	fs.StringVar(&f.input, "input", "", "upsert JSON file or - for stdin")
	fs.BoolVar(&f.Publish, "publish", false, "publish after upsert")
	fs.StringVar(&f.Actor, "actor", "operator", "audit actor")
	fs.StringVar(&f.Key, "idempotency-key", "", "mutation key (generated if omitted)")
	fs.StringVar(&f.List.Status, "status", "", "active, draft, published or trash")
	fs.StringVar(&f.List.Query, "query", "", "search title and body")
	fs.StringVar(&f.List.Taxonomy, "taxonomy", "", "taxonomy slug or ID")
	fs.StringVar(&f.List.TaxonomyKind, "taxonomy-kind", "", "category or tag")
	fs.IntVar(&f.List.Page, "page", 1, "list page")
	fs.IntVar(&f.List.Limit, "limit", 50, "entries per page (1-100)")
}

func (f *entryFlags) prepare(fs *flag.FlagSet, mode string, stdin io.Reader) error {
	f.Mode = mode
	var flagErr error
	fs.Visit(func(opt *flag.Flag) {
		allowed := false
		switch opt.Name {
		case "config", "secrets", "mode", "kind":
			allowed = true
		case "status", "query", "taxonomy", "taxonomy-kind", "page", "limit":
			allowed = mode == "list"
		case "id", "slug":
			allowed = mode != "list"
		case "input", "publish":
			allowed = mode == "upsert"
			if opt.Name == "publish" {
				f.publishSet = true
			}
		case "revision", "actor", "idempotency-key":
			allowed = mode != "list" && mode != "get"
			if opt.Name == "revision" {
				f.revisionSet = true
			}
			if opt.Name == "idempotency-key" {
				f.ExplicitKey = true
			}
		}
		if !allowed && flagErr == nil {
			flagErr = fmt.Errorf("entry %s does not accept --%s", mode, opt.Name)
		}
	})
	if flagErr != nil {
		return flagErr
	}
	f.ID = strings.TrimSpace(f.ID)
	f.Input.Slug = strings.TrimSpace(f.Input.Slug)
	switch mode {
	case "list":
		switch f.List.Status {
		case "", store.ListStatusActive, "draft", "published", "trash":
		default:
			return errors.New("invalid entry --status")
		}
		if f.List.Page < 1 || f.List.Page > 1000000 || f.List.Limit < 1 || f.List.Limit > 100 {
			return errors.New("entry requires --page 1-1000000 and --limit 1-100")
		}
		if k := f.List.TaxonomyKind; k != "" && k != "category" && k != "tag" {
			return errors.New("invalid --taxonomy-kind")
		}
	case "get", "publish", "withdraw", "trash", "restore":
		if f.ID == "" && f.Input.Slug == "" {
			return fmt.Errorf("entry %s requires --id or --slug", mode)
		}
	case "upsert":
		if f.input == "" {
			return errors.New("entry upsert requires --input")
		}
		if err := f.readInput(stdin); err != nil {
			return fmt.Errorf("entry --input: %w", err)
		}
	default:
		return fmt.Errorf("unknown entry mode %q", mode)
	}
	if k := f.Input.Kind; k != "" && k != "post" && k != "page" {
		return errors.New("entry --kind must be post or page")
	}
	return f.ValidateOperator()
}

func (f *entryFlags) readInput(r io.Reader) error {
	if f.input != "-" {
		file, err := os.Open(f.input)
		if err != nil {
			return err
		}
		defer file.Close()
		r = file
	} else if r == nil {
		r = os.Stdin
	}
	const maxInput = 8 << 20
	data, err := io.ReadAll(io.LimitReader(r, maxInput+1))
	if err != nil {
		return err
	}
	if len(data) > maxInput {
		return errors.New("JSON exceeds 8 MiB")
	}
	var payload *struct {
		store.EntryInput
		ID       string `json:"id"`
		Revision *int64 `json:"revision"`
		Publish  *bool  `json:"publish"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&payload); err != nil {
		return err
	}
	if payload == nil {
		return errors.New("expected a JSON object")
	}
	if dec.Decode(new(json.RawMessage)) != io.EOF {
		return errors.New("unexpected data after JSON object")
	}
	payload.ID = strings.TrimSpace(payload.ID)
	payload.Slug = strings.TrimSpace(payload.Slug)
	for _, field := range []struct {
		name, flag string
		value      *string
	}{
		{"id", f.ID, &payload.ID}, {"slug", f.Input.Slug, &payload.Slug}, {"kind", f.Input.Kind, &payload.Kind},
	} {
		if field.flag != "" {
			if *field.value != "" && field.flag != *field.value {
				return fmt.Errorf("--%s conflicts with JSON", field.name)
			}
			*field.value = field.flag
		}
	}
	if payload.Revision != nil {
		if f.revisionSet && f.Revision != *payload.Revision {
			return errors.New("--revision conflicts with JSON")
		}
		f.Revision = *payload.Revision
	}
	if payload.Publish != nil {
		if f.publishSet && f.Publish != *payload.Publish {
			return errors.New("--publish conflicts with JSON")
		}
		f.Publish = *payload.Publish
	}
	f.ID, f.Input = payload.ID, payload.EntryInput
	return nil
}
