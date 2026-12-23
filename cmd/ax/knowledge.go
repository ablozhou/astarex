package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/ablozhou/astarex/pkg/knowledge"
	"github.com/ablozhou/astarex/pkg/rag"
)

const kbUsage = `usage:
  ax kb create <collection>
  ax kb add [--id ID] [--locator TEXT] [--expected REV] <collection> <file-or-dir>
  ax kb list <collection>
  ax kb index|rebuild <collection>
  ax kb search [--top-k 5] [--rag-url URL] <collection> <query>
  ax kb fetch [--revision REV] <collection> <id>
  ax kb delete [--expected REV] <collection> <id>`

func cmdKB(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New(kbUsage)
	}
	op := args[0]
	flags := flag.NewFlagSet("ax kb "+op, flag.ContinueOnError)
	var id, locator, revision, endpoint string
	var topK int
	count := 2
	switch op {
	case "create", "list", "index", "rebuild":
		count = 1
	case "add":
		flags.StringVar(&id, "id", "", "Stable ID for one file")
		flags.StringVar(&locator, "locator", "", "Page or timestamp for one file")
		flags.StringVar(&revision, "expected", "", "Required current revision for one file")
	case "search":
		flags.IntVar(&topK, "top-k", 5, "Maximum passage count")
		flags.StringVar(&endpoint, "rag-url", "", "Send authorized plaintext to this trusted retrieval endpoint")
	case "fetch":
		flags.StringVar(&revision, "revision", "", "Require this exact revision")
	case "delete":
		flags.StringVar(&revision, "expected", "", "Required current revision")
	case "--help", "-h", "help":
		fmt.Println(kbUsage)
		return nil
	default:
		return errors.New(kbUsage)
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != count {
		return errors.New(kbUsage)
	}
	c, _, err := loadLocalClient()
	if err != nil {
		return err
	}
	service := knowledge.Service{Client: c}
	name, arg := flags.Arg(0), flags.Arg(1)
	var result any
	switch op {
	case "create":
		err = service.Create(ctx, name)
		result = map[string]string{"collection": name}
	case "add":
		inputs, e := knowledgeInputs(ctx, arg, id, locator, revision)
		if e != nil {
			return e
		}
		result, err = service.Ingest(ctx, name, inputs)
	case "list":
		result, err = service.List(ctx, name)
	case "index", "rebuild":
		result, err = service.Refresh(ctx, name, op == "rebuild")
	case "search":
		if endpoint != "" {
			service.Retriever, err = rag.NewHTTP(endpoint, nil)
			if err != nil {
				return err
			}
		}
		result, err = service.Search(ctx, name, arg, topK)
	case "fetch":
		result, err = service.Fetch(ctx, name, arg, revision)
	case "delete":
		err = service.Delete(ctx, name, arg, revision)
		result = map[string]string{"deleted": arg}
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

func knowledgeInputs(ctx context.Context, src, id, locator, expected string) ([]knowledge.Input, error) {
	info, err := os.Lstat(src)
	if err != nil {
		return nil, err
	}
	if info.IsDir() && (id != "" || locator != "" || expected != "") {
		return nil, errors.New("--id, --locator and --expected require a single file")
	}
	var inputs []knowledge.Input
	total := 0
	err = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if !d.IsDir() && !d.Type().IsRegular() {
			return fmt.Errorf("refusing link or special file %s", p)
		}
		if d.IsDir() {
			if p != src && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		key := id
		if info.IsDir() {
			if strings.HasPrefix(d.Name(), ".") {
				return nil
			}
			switch strings.ToLower(filepath.Ext(d.Name())) {
			case ".txt", ".md", ".markdown", ".srt", ".vtt":
			default:
				return nil
			}
			rel, e := filepath.Rel(src, p)
			if e != nil {
				return e
			}
			key = filepath.ToSlash(rel)
		} else if key == "" {
			key = filepath.Base(p)
		}
		f, e := os.Open(p)
		if e != nil {
			return e
		}
		defer f.Close()
		b, e := io.ReadAll(io.LimitReader(f, knowledge.MaxText+1))
		if e != nil {
			return e
		}
		total += len(b)
		if len(b) > knowledge.MaxText || total > knowledge.MaxBatch {
			return fmt.Errorf("text import limit exceeded at %s", p)
		}
		inputs = append(inputs, knowledge.Input{SourceID: key, Text: string(b), Locator: locator, ExpectedRevision: expected})
		return nil
	})
	return inputs, err
}
