// Copyright (C) 2026 Murilo Gomes <profmugomes.com.br>
// SPDX-License-Identifier: MIT

// Site: https://www.profmugomes.com.br

package mgrender

import (
	"bytes"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log"
	"maps"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

const (
	htmlContentType = "text/html; charset=utf-8"
	textContentType = "text/plain; charset=utf-8"
	genericErrorMessage = "Erro interno do servidor."
)

var (
	errEmptyPath       = errors.New("mgrender: caminho de template vazio")
	errPathOutsideRoot = errors.New(
		"mgrender: caminho de template fora do diretório permitido",
	)
)

type Renderer struct {
	mu sync.RWMutex

	layoutDefault string
	pageFile      []string
	data          map[string]any
	root          string
	errorHandler  func(error)

	fsys fs.FS

	cacheMu      sync.RWMutex
	cache        map[string]*template.Template
	cacheEnabled bool
	gen          uint64
}

type Option func(*Renderer)

func WithFS(fsys fs.FS) Option {
	return func(p *Renderer) {
		if fsys != nil {
			p.fsys = fsys
		}
	}
}

func WithCache(enabled bool) Option {
	return func(p *Renderer) {
		p.cacheEnabled = enabled
	}
}

func WithoutCache() Option {
	return WithCache(false)
}

type Context struct {
	renderer *Renderer

	mu       sync.Mutex
	pageFile []string
	data     map[string]any
	written  bool
}

func New(layout string, opts ...Option) *Renderer {
	p := &Renderer{
		layoutDefault: layout,
		data:          make(map[string]any),
		cache:         make(map[string]*template.Template),
		cacheEnabled:  true,
	}

	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}

	return p
}

func (p *Renderer) SetRoot(dir string) error {
	if dir == "" {
		return errEmptyPath
	}

	root, err := p.resolveRoot(dir)
	if err != nil {
		return err
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if len(p.pageFile) > 0 {
		return errors.New(
			"mgrender: SetRoot deve ser chamado antes de AddFile",
		)
	}

	p.root = root

	// Invalida o cache e parses em andamento.
	p.resetCache()

	return nil
}

func (p *Renderer) resolveRoot(dir string) (string, error) {
	if p.fsys != nil {
		cleaned := path.Clean(dir)

		if cleaned == ".." ||
			strings.HasPrefix(cleaned, "../") ||
			path.IsAbs(cleaned) ||
			!fs.ValidPath(cleaned) {
			return "", fmt.Errorf(
				"mgrender: diretório raiz inválido %q",
				dir,
			)
		}

		info, err := fs.Stat(p.fsys, cleaned)
		if err != nil {
			return "", fmt.Errorf(
				"mgrender: diretório raiz inválido %q: %w",
				dir,
				err,
			)
		}

		if !info.IsDir() {
			return "", fmt.Errorf("mgrender: %q não é um diretório", dir)
		}

		return cleaned, nil
	}

	abs, err := filepath.Abs(filepath.Clean(dir))
	if err != nil {
		return "", fmt.Errorf("mgrender: diretório raiz inválido %q: %w", dir, err)
	}

	canonical, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("mgrender: diretório raiz inválido %q: %w", dir, err)
	}

	info, err := os.Stat(canonical)
	if err != nil {
		return "", fmt.Errorf("mgrender: diretório raiz inválido %q: %w", dir, err)
	}

	if !info.IsDir() {
		return "", fmt.Errorf("mgrender: %q não é um diretório", dir)
	}

	return canonical, nil
}

func (p *Renderer) SetErrorHandler(f func(error)) {
	p.mu.Lock()
	p.errorHandler = f
	p.mu.Unlock()
}

func (p *Renderer) Reload() {
	p.resetCache()
}

func (p *Renderer) resetCache() {
	p.cacheMu.Lock()
	p.gen++
	p.cache = make(map[string]*template.Template)
	p.cacheMu.Unlock()
}

func (p *Renderer) AddFile(value string) {
	p.mu.Lock()
	err := p.addFileLocked(value)
	p.mu.Unlock()

	if err != nil {
		p.reportError(err)
	}
}

func (p *Renderer) addFileLocked(value string) error {
	resolved, err := p.resolvePath(p.root, value)
	if err != nil {
		return err
	}

	existing := slices.Concat([]string{p.layoutDefault}, p.pageFile)

	if err := p.validateBaseName(resolved, existing...); err != nil {
		return err
	}

	p.pageFile = append(p.pageFile, resolved)

	return nil
}

func (p *Renderer) SetData(key string, value any) {
	p.mu.Lock()
	if p.data == nil {
		p.data = make(map[string]any)
	}
	p.data[key] = value
	p.mu.Unlock()
}

func (p *Renderer) Handle(
	handler func(*Context, http.ResponseWriter, *http.Request),
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, err := p.newContext()
		if err != nil {
			p.reportError(err)
			writeGenericError(w)
			return
		}

		handler(ctx, w, r)

		if !ctx.isWritten() {
			ctx.Show(w, http.StatusOK)
		}
	}
}

func (c *Context) isWritten() bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.written
}

func (p *Renderer) newContext() (*Context, error) {
	p.mu.RLock()
	layout := p.layoutDefault
	globals := slices.Clone(p.pageFile)
	data := maps.Clone(p.data)
	root := p.root
	p.mu.RUnlock()

	layoutPath, err := p.resolvePath(root, layout)
	if err != nil {
		return nil, fmt.Errorf("mgrender: layout padrão inválido: %w", err)
	}

	return &Context{
		renderer: p,
		pageFile: slices.Concat([]string{layoutPath}, globals),
		data:     data,
	}, nil
}

func (c *Context) AddFile(value string) {
	c.renderer.mu.RLock()
	root := c.renderer.root
	c.renderer.mu.RUnlock()

	resolved, err := c.renderer.resolvePath(root, value)
	if err != nil {
		c.renderer.reportError(err)
		return
	}

	c.mu.Lock()
	err = c.renderer.validateBaseName(resolved, c.pageFile...)
	if err == nil {
		c.pageFile = append(c.pageFile, resolved)
	}
	c.mu.Unlock()

	if err != nil {
		c.renderer.reportError(err)
	}
}

func (c *Context) SetData(key string, value any) {
	c.mu.Lock()
	if c.data == nil {
		c.data = make(map[string]any)
	}
	c.data[key] = value
	c.mu.Unlock()
}

func (c *Context) SkipRender() {
	c.mu.Lock()
	c.written = true
	c.mu.Unlock()
}

func (c *Context) Show(w http.ResponseWriter, status int) {
	c.mu.Lock()
	if c.written {
		c.mu.Unlock()
		return
	}
	c.written = true

	files := slices.Clone(c.pageFile)
	data := maps.Clone(c.data)
	c.mu.Unlock()

	if status < 200 || status > 599 {
		c.renderer.reportError(
			fmt.Errorf("mgrender: status HTTP inválido: %d", status),
		)
		writeGenericError(w)
		return
	}

	if len(files) == 0 {
		c.renderer.reportError(
			errors.New("mgrender: nenhum template configurado"),
		)
		writeGenericError(w)
		return
	}

	layoutName := c.renderer.baseName(files[0])

	tpl, err := c.renderer.load(files)
	if err != nil {
		c.renderer.reportError(err)
		writeGenericError(w)
		return
	}

	var buf bytes.Buffer

	if err := tpl.ExecuteTemplate(&buf, layoutName, data); err != nil {
		c.renderer.reportError(
			fmt.Errorf(
				"mgrender: erro ao renderizar %q: %w",
				layoutName,
				err,
			),
		)

		writeGenericError(w)
		return
	}

	header := w.Header()
	header.Set("Content-Type", htmlContentType)
	header.Set("X-Content-Type-Options", "nosniff")

	w.WriteHeader(status)

	if _, err := w.Write(buf.Bytes()); err != nil {
		c.renderer.reportError(
			fmt.Errorf("mgrender: erro ao escrever resposta: %w", err),
		)
	}
}

func (p *Renderer) load(files []string) (*template.Template, error) {
	if !p.cacheEnabled {
		return p.parse(files)
	}

	key := strings.Join(files, "\x00")

	p.cacheMu.RLock()
	gen := p.gen
	tpl, ok := p.cache[key]
	p.cacheMu.RUnlock()

	if ok {
		return tpl, nil
	}

	tpl, err := p.parse(files)
	if err != nil {
		return nil, err
	}

	return p.storeTemplate(key, gen, tpl), nil
}

func (p *Renderer) parse(files []string) (*template.Template, error) {
	if len(files) == 0 {
		return nil, errors.New("mgrender: nenhum template configurado")
	}

	if err := p.validateBaseNames(files); err != nil {
		return nil, err
	}

	if p.fsys != nil {
		return parseFS(p.fsys, files)
	}

	tpl, err := template.ParseFiles(files...)
	if err != nil {
		return nil, fmt.Errorf("mgrender: erro ao carregar templates: %w", err)
	}

	return tpl, nil
}

func parseFS(fsys fs.FS, files []string) (*template.Template, error) {
	var root *template.Template

	for i, name := range files {
		content, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, fmt.Errorf(
				"mgrender: erro ao carregar template %q: %w",
				name,
				err,
			)
		}

		base := path.Base(name)

		if i == 0 {
			root = template.New(base)

			if _, err := root.Parse(string(content)); err != nil {
				return nil, fmt.Errorf(
					"mgrender: erro ao carregar template %q: %w",
					name,
					err,
				)
			}

			continue
		}

		if _, err := root.New(base).Parse(string(content)); err != nil {
			return nil, fmt.Errorf(
				"mgrender: erro ao carregar template %q: %w",
				name,
				err,
			)
		}
	}

	return root, nil
}

func (p *Renderer) storeTemplate(
	key string,
	gen uint64,
	tpl *template.Template,
) *template.Template {
	p.cacheMu.Lock()
	defer p.cacheMu.Unlock()

	if p.gen != gen {
		return tpl
	}

	if cached, ok := p.cache[key]; ok {
		return cached
	}

	if p.cache == nil {
		p.cache = make(map[string]*template.Template)
	}

	p.cache[key] = tpl

	return tpl
}

// baseName devolve o nome que o html/template usará para o arquivo.
func (p *Renderer) baseName(name string) string {
	if p.fsys != nil {
		return path.Base(name)
	}

	return filepath.Base(name)
}

func (p *Renderer) validateBaseName(name string, existing ...string) error {
	base := p.baseName(name)

	for _, other := range existing {
		if other == "" {
			continue
		}

		if p.baseName(other) == base {
			return fmt.Errorf(
				"mgrender: nome de template duplicado %q: %q e %q",
				base,
				other,
				name,
			)
		}
	}

	return nil
}

func (p *Renderer) validateBaseNames(files []string) error {
	for i, file := range files {
		if err := p.validateBaseName(file, files[:i]...); err != nil {
			return err
		}
	}

	return nil
}

func (p *Renderer) resolvePath(root, name string) (string, error) {
	if p.fsys != nil {
		return resolveFSPath(root, name)
	}

	return resolveOSPath(root, name)
}

func resolveFSPath(root, name string) (string, error) {
	if name == "" {
		return "", errEmptyPath
	}

	cleaned := path.Clean(name)
	if cleaned == "." {
		return "", errEmptyPath
	}

	if cleaned == ".." ||
		strings.HasPrefix(cleaned, "../") ||
		path.IsAbs(cleaned) {
		return "", fmt.Errorf("%w: %q", errPathOutsideRoot, name)
	}

	resolved := cleaned

	if root != "" && root != "." {
		if resolved != root && !strings.HasPrefix(resolved, root+"/") {
			resolved = path.Join(root, resolved)
		}

		if resolved != root && !strings.HasPrefix(resolved, root+"/") {
			return "", fmt.Errorf("%w: %q", errPathOutsideRoot, name)
		}
	}

	if !fs.ValidPath(resolved) {
		return "", fmt.Errorf("mgrender: caminho inválido %q", name)
	}

	return resolved, nil
}

func resolveOSPath(root, name string) (string, error) {
	if name == "" {
		return "", errEmptyPath
	}

	cleaned := filepath.Clean(name)
	if cleaned == "." {
		return "", errEmptyPath
	}
	
	if cleaned == ".." ||
		strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %q", errPathOutsideRoot, name)
	}

	if root == "" {
		return cleaned, nil
	}

	resolved := cleaned
	if !filepath.IsAbs(resolved) {
		resolved = filepath.Join(root, resolved)
	}

	abs, err := filepath.Abs(resolved)
	if err != nil {
		return "", fmt.Errorf("mgrender: caminho inválido %q: %w", name, err)
	}

	canonical, err := evalPath(abs)
	if err != nil {
		return "", fmt.Errorf("mgrender: caminho inválido %q: %w", name, err)
	}

	rel, err := filepath.Rel(root, canonical)
	if err != nil {
		return "", fmt.Errorf("mgrender: caminho inválido %q: %w", name, err)
	}

	if rel == ".." ||
		strings.HasPrefix(rel, ".."+string(filepath.Separator)) ||
		filepath.IsAbs(rel) {
		return "", fmt.Errorf("%w: %q", errPathOutsideRoot, name)
	}

	return canonical, nil
}

func evalPath(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err == nil {
		return resolved, nil
	}

	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}

	current := path
	remainder := ""

	for {
		parent := filepath.Dir(current)
		if parent == current {
			return "", err
		}

		remainder = filepath.Join(filepath.Base(current), remainder)
		current = parent

		resolved, evalErr := filepath.EvalSymlinks(current)
		if evalErr == nil {
			if remainder == "" {
				return resolved, nil
			}

			return filepath.Join(resolved, remainder), nil
		}

		if !errors.Is(evalErr, os.ErrNotExist) {
			return "", evalErr
		}
	}
}

func (p *Renderer) reportError(err error) {
	if err == nil {
		return
	}

	p.mu.RLock()
	handler := p.errorHandler
	p.mu.RUnlock()

	if handler == nil {
		log.Printf("mgrender: %v", err)
		return
	}

	handler(err)
}

func writeGenericError(w http.ResponseWriter) {
	header := w.Header()
	header.Set("Content-Type", textContentType)
	header.Set("X-Content-Type-Options", "nosniff")

	w.WriteHeader(http.StatusInternalServerError)

	_, _ = io.WriteString(w, genericErrorMessage+"\n")
}
