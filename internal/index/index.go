package index

import (
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
	tree_sitter_php "github.com/tree-sitter/tree-sitter-php/bindings/go"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/lsp"
)

// ParamInfo describes a single parameter of a function or method.
type ParamInfo struct {
	Name        string // without leading '$'
	Label       string // full source parameter text
	NativeType  string
	Variadic    bool
	Optional    bool
	Options     map[string][]string
	ByReference bool
	Output      *ReferenceOutput
	Callback    []string // Argument types supplied to a captured callback.
}

// Symbol describes a single indexed PHP declaration.
type Symbol struct {
	Name             string
	FQN              string
	Container        string
	Kind             lsp.SymbolKind
	Detail           string
	Initializer      string // Short source expression for declaration hovers.
	Doc              string
	URI              string
	Range            lsp.Range
	SelectionRange   lsp.Range
	Getter           *PropertyGetter
	Factory          *FactoryCall
	ClassColumns     map[string]string
	ReturnsQuery     bool           // Returns the first Eloquent builder parameter unchanged.
	Definitions      []lsp.Location // Distinct method declarations of a union receiver.
	Params           []ParamInfo
	Generic          *GenericSignature
	IsAbstract       bool
	IsFinal          bool
	ReturnsReference bool
	IsPromoted       bool
	Virtual          bool
	ClassCast        bool
	LiteralKey       string // Simple class constants used as array offsets.
	ClassString      string // Static property initialized with a literal Foo::class.
	IsReadonly       bool
	NativeType       string // PHP property or return declaration, excluding PHPDoc and inferred types
	ObjectType       string // declared property or return type, resolved in this file's scope
	Visibility       string
	IsStatic         bool
	IsBuiltin        bool
	HasDeprecated    bool
}

type TraitAlias struct{ Name, Source, Trait, Visibility string }

// TypeSymbol stores a class, interface, trait, or enum and its members/relations.
type TypeSymbol struct {
	Symbol
	Parent            string
	Templates         []Template
	GenericBases      []string
	Interfaces        []string
	Traits            []string
	IsReadonly        bool
	IsTrait           bool
	Incomplete        bool
	IsEnum            bool
	IsBackedEnum      bool
	EnumBacking       string
	ModelFields       map[string]*Symbol
	Relations         map[string]string
	Accessor          string
	Bindings          map[string]string
	Macros            []*Symbol
	Proxy             string
	TraitAliases      map[string]TraitAlias
	TraitVisibility   map[string]string
	DynamicProperties map[string]bool
	ContextWrites     map[string][]string // member -> fields receiving $this->field->member writes
	AllowsDynamic     bool
	Methods           map[string]*Symbol // lowercase name -> method
	Properties        map[string]*Symbol // exact name without $ -> property
	Constants         map[string]*Symbol // exact name -> class const or enum case
}

type fileSymbols struct {
	LaravelKeys []LaravelKey
	Types       []*TypeSymbol
	Functions   []*Symbol
	Consts      []*Symbol
	Names       []uint32
	MemberNames []uint32
	Bootstrap   map[string]string
	Calls       map[string][][]argumentHint
	Options     map[string][]callbackUse
	live        bool
	digest      [32]byte
}

// Index is a thread-safe workspace symbol table backed by tree-sitter-php.
type Index struct {
	mu             sync.RWMutex
	cfg            config.Config
	encoding       document.Encoding
	bindings       map[string]map[*TypeSymbol]string
	bootstrap      *fileSymbols
	macroProviders map[*TypeSymbol]bool
	traitUsers     map[string]map[*TypeSymbol]bool
	keyFiles       map[string][]LaravelKey
	files          map[string]*fileSymbols
	outputMethods  map[string]int
	byName         map[uint32]map[string]struct{}
	revisions      map[string]uint64      // per-file tickets invalidate in-flight disk reads
	typesByFQN     map[string]*TypeSymbol // lowercase FQN
	funcsByFQN     map[string]*Symbol     // lowercase FQN
	constsByFQN    map[string]*Symbol     // exact FQN
}

func New(cfg config.Config, enc document.Encoding) *Index {
	if enc == "" {
		enc = document.EncodingUTF16
	}
	idx := &Index{
		cfg:            cfg,
		outputMethods:  make(map[string]int),
		encoding:       enc,
		keyFiles:       make(map[string][]LaravelKey),
		files:          make(map[string]*fileSymbols),
		bindings:       make(map[string]map[*TypeSymbol]string),
		macroProviders: make(map[*TypeSymbol]bool),
		traitUsers:     make(map[string]map[*TypeSymbol]bool),
		byName:         make(map[uint32]map[string]struct{}),
		revisions:      make(map[string]uint64),
		typesByFQN:     make(map[string]*TypeSymbol),
		funcsByFQN:     make(map[string]*Symbol),
		constsByFQN:    make(map[string]*Symbol),
	}
	idx.registerBuiltins(cfg.PHPVersion)
	return idx
}

func (idx *Index) RootPath() string { return idx.cfg.RootPath }

func (idx *Index) PHPVersion() config.PHPVersion { return idx.cfg.PHPVersion }

func (idx *Index) SetEncoding(enc document.Encoding) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if enc == document.EncodingUTF8 || enc == document.EncodingUTF16 {
		idx.encoding = enc
	}
}

func (idx *Index) positionEncoding() document.Encoding {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.encoding
}

// Excluded files and Laravel runtime snapshots must not replace declarations,
// including when a snapshot is opened and then closed in the editor.
func (idx *Index) excludedPath(path string) bool {
	if idx.cfg.RootPath == "" {
		return false
	}
	rel, err := filepath.Rel(idx.cfg.RootPath, path)
	if err != nil {
		return false
	}
	if filepath.IsLocal(rel) && rel != "." && idx.matchesExclude(filepath.ToSlash(rel)) {
		return true
	}
	dir, rest, _ := strings.Cut(filepath.ToSlash(rel), "/")
	if dir != "storage" {
		return false
	}
	sub, _, _ := strings.Cut(rest, "/")
	return sub == "framework" || sub == "logs"
}

func (idx *Index) skipDirectory(name string) bool {
	switch name {
	case ".git", "node_modules", ".idea", ".vscode":
		return true
	case "vendor":
		return !idx.cfg.IndexVendor
	}
	return false
}

func (idx *Index) hasFile(uri string) bool {
	key := document.NormalizeURI(uri)
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	_, ok := idx.files[key]
	return ok
}

// RefreshWatchedFile applies the same workspace filters as the initial scan.
// A lazily loaded vendor file can still change after it was first resolved.
func (idx *Index) RefreshWatchedFile(uri string, deleted bool) {
	path, ok := config.URIToPath(uri)
	if !ok || idx.cfg.RootPath == "" {
		return
	}
	if !strings.EqualFold(filepath.Ext(path), ".php") {
		idx.refreshResource(path, deleted)
		return
	}
	rel, err := filepath.Rel(idx.cfg.RootPath, path)
	if err != nil || !filepath.IsLocal(rel) || idx.excludedPath(filepath.Join(idx.cfg.RootPath, rel)) {
		return
	}
	for _, dir := range strings.Split(filepath.ToSlash(filepath.Dir(rel)), "/") {
		if idx.skipDirectory(dir) && !idx.hasFile(uri) {
			return
		}
	}
	if deleted {
		idx.RemoveFile(uri)
		return
	}
	if info, err := os.Stat(path); err == nil && info.Size() > 2*1024*1024 {
		idx.RemoveFile(uri)
		return
	}
	idx.ReloadFile(uri)
}

// UpdateDocument refreshes the index entry for an already-parsed open document.
func (idx *Index) UpdateDocument(v document.View) {
	if v.Root == nil {
		return
	}
	if path, ok := config.URIToPath(v.URI); ok && idx.excludedPath(path) {
		return
	}
	symbols := idx.extractFileSymbols(v.URI, v.Src, v.Lines, v.Root, v.Encoding)
	symbols.live = true
	symbols.digest = sha256.Sum256(v.Src)
	key := document.NormalizeURI(v.URI)
	idx.mu.Lock()
	defer idx.mu.Unlock()
	idx.replaceLocked(key, symbols)
}

// RemoveFile drops a file's indexed symbols.
func (idx *Index) RemoveFile(uri string) {
	key := document.NormalizeURI(uri)
	idx.mu.Lock()
	defer idx.mu.Unlock()
	idx.replaceLocked(key, nil)
}

// ReloadFile re-reads a file from disk (or removes it if deleted).
func (idx *Index) ReloadFile(uri string) {
	p, ok := config.URIToPath(uri)
	if !ok {
		idx.RemoveFile(uri)
		return
	}
	if idx.excludedPath(p) {
		return
	}
	data, err := os.ReadFile(p)
	if err != nil {
		idx.RemoveFile(uri)
		return
	}
	parser := tree_sitter.NewParser()
	defer parser.Close()
	if err := parser.SetLanguage(tree_sitter.NewLanguage(tree_sitter_php.LanguagePHP())); err != nil {
		return
	}
	tree := parser.Parse(data, nil)
	if tree == nil {
		return
	}
	defer tree.Close()
	symbols := idx.extractFileSymbols(uri, data, document.NewLineIndex(data), tree.RootNode(), idx.positionEncoding())
	symbols.digest = sha256.Sum256(data)
	key := document.NormalizeURI(uri)
	idx.mu.Lock()
	defer idx.mu.Unlock()
	idx.replaceLocked(key, symbols)
}

func (idx *Index) removeLocked(key string) {
	prev, ok := idx.files[key]
	if !ok {
		return
	}
	if idx.bootstrap == prev {
		idx.bootstrap = nil
	}
	for _, ts := range prev.Types {
		idx.trackOutputs(ts, -1)
		delete(idx.macroProviders, ts)
		for _, trait := range ts.Traits {
			key := strings.ToLower(trait)
			delete(idx.traitUsers[key], ts)
			if len(idx.traitUsers[key]) == 0 {
				delete(idx.traitUsers, key)
			}
		}
		for key := range ts.Bindings {
			delete(idx.bindings[key], ts)
			if len(idx.bindings[key]) == 0 {
				delete(idx.bindings, key)
			}
		}
		if cur := idx.typesByFQN[strings.ToLower(ts.FQN)]; cur == ts {
			delete(idx.typesByFQN, strings.ToLower(ts.FQN))
		}
	}
	for _, fn := range prev.Functions {
		if cur := idx.funcsByFQN[strings.ToLower(fn.FQN)]; cur == fn {
			delete(idx.funcsByFQN, strings.ToLower(fn.FQN))
		}
	}
	for _, cn := range prev.Consts {
		if cur := idx.constsByFQN[cn.FQN]; cur == cn {
			delete(idx.constsByFQN, cn.FQN)
		}
	}
	for _, name := range prev.Names {
		delete(idx.byName[name], key)
		if len(idx.byName[name]) == 0 {
			delete(idx.byName, name)
		}
	}
	delete(idx.files, key)
}

func (idx *Index) replaceLocked(key string, fsyms *fileSymbols) {
	idx.revisions[key]++
	idx.removeLocked(key)
	delete(idx.keyFiles, key)
	if fsyms == nil {
		return
	}
	idx.files[key] = fsyms
	if len(fsyms.LaravelKeys) > 0 {
		idx.keyFiles[key] = fsyms.LaravelKeys
	}
	for _, ts := range fsyms.Types {
		idx.trackOutputs(ts, 1)
	}
	if fsyms.Bootstrap != nil && (idx.cfg.RootPath == "" || key == document.NormalizeURI(config.PathToURI(filepath.Join(idx.cfg.RootPath, "bootstrap", "app.php")))) {
		idx.bootstrap = fsyms
	}
	for _, name := range fsyms.Names {
		if idx.byName[name] == nil {
			idx.byName[name] = make(map[string]struct{})
		}
		idx.byName[name][key] = struct{}{}
	}
	idx.bindSymbolsLocked(fsyms)
}

func (idx *Index) bindSymbolsLocked(fsyms *fileSymbols) {
	for _, ts := range fsyms.Types {
		// A bundled SDK can contain a non-autoloaded class with the same
		// global name as a PHP builtin. Keep the runtime declaration.
		if existing := idx.typesByFQN[strings.ToLower(ts.FQN)]; existing != nil && existing.IsBuiltin {
			continue
		}
		for _, trait := range ts.Traits {
			key := strings.ToLower(trait)
			if idx.traitUsers[key] == nil {
				idx.traitUsers[key] = make(map[*TypeSymbol]bool)
			}
			idx.traitUsers[key][ts] = true
		}
		if len(ts.Macros) > 0 {
			idx.macroProviders[ts] = true
		}
		for key, value := range ts.Bindings {
			if idx.bindings[key] == nil {
				idx.bindings[key] = make(map[*TypeSymbol]string)
			}
			idx.bindings[key][ts] = value
		}
		idx.typesByFQN[strings.ToLower(ts.FQN)] = ts
	}
	for _, fn := range fsyms.Functions {
		key := strings.ToLower(fn.FQN)
		if existing := idx.funcsByFQN[key]; existing != nil && existing.IsBuiltin {
			continue
		}
		idx.funcsByFQN[key] = fn
	}
	for _, cn := range fsyms.Consts {
		idx.constsByFQN[cn.FQN] = cn
	}
}

// FindType returns the TypeSymbol matching fqn (case-insensitive), falling back to PSR-4 lazy load.
func (idx *Index) FindType(fqn string) *TypeSymbol {
	fqn = trimFQN(fqn)
	if fqn == "" || strings.ContainsAny(fqn, "|&") {
		return nil
	}
	key := strings.ToLower(fqn)

	idx.mu.RLock()
	ts, ok := idx.typesByFQN[key]
	idx.mu.RUnlock()
	if ok {
		return ts
	}

	// A concurrent loader can publish the symbol between the two lookups.
	idx.tryLoadPSR4(fqn)
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.typesByFQN[key]
}

func (idx *Index) FindFunction(candidates []string) *Symbol {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	for _, c := range candidates {
		if sym, ok := idx.funcsByFQN[strings.ToLower(trimFQN(c))]; ok {
			return sym
		}
	}
	return nil
}

func (idx *Index) FindConst(candidates []string) *Symbol {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	for _, c := range candidates {
		if sym, ok := idx.constsByFQN[trimFQN(c)]; ok {
			return sym
		}
	}
	return nil
}

// FindMethod resolves a method on classFQN or any used trait, parent class, or interface.
func (idx *Index) FindMethod(classFQN, name string) *Symbol {
	return idx.FindMethodFrom(classFQN, name, "")
}

// FindMethodFrom preserves the lexical scope when resolving a trait receiver.
func (idx *Index) FindMethodFrom(classFQN, name, caller string) *Symbol {
	if CompositeType(classFQN) {
		return idx.compositeMember(SplitType(classFQN, '|'), name, "method", caller)
	}
	if sym := idx.laravelMethod(classFQN, name); sym != nil {
		return sym
	}
	return idx.proxyMethod(idx.FindType(classFQN), name)
}

// FindProperty resolves a property (name without leading '$') on classFQN or ancestors/traits.
func (idx *Index) FindProperty(classFQN, name string) *Symbol {
	return idx.FindPropertyFrom(classFQN, name, "")
}

// FindPropertyFrom uses the same trait scope as FindMethodFrom.
func (idx *Index) FindPropertyFrom(classFQN, name, caller string) *Symbol {
	if CompositeType(classFQN) {
		return idx.compositeMember(SplitType(classFQN, '|'), name, "property", caller)
	}
	class := classFQN
	class, _, _ = strings.Cut(class, "<")
	p := idx.findMember(class, strings.TrimPrefix(name, "$"), "property", make(map[string]bool))
	if p == nil {
		return nil
	}
	if p.Getter != nil {
		source := idx.findMember(p.Container, p.Getter.Property, "property", make(map[string]bool))
		if source != nil && source.ObjectType != "" {
			if getter := idx.FindMethod(source.ObjectType, p.Getter.Method); getter != nil {
				copy := *p
				copy.ObjectType = getter.ObjectType
				if copy.ObjectType == "self" {
					copy.ObjectType = getter.Container
				}
				if copy.ObjectType == "static" {
					copy.ObjectType = source.ObjectType
				}
				p = &copy
			}
		}
	}
	return p
}

// FindClassConst resolves a class constant or enum case on classFQN or ancestors/traits/interfaces.
func (idx *Index) FindClassConst(classFQN, name string) *Symbol {
	if CompositeType(classFQN) {
		return idx.compositeMember(SplitType(classFQN, '|'), name, "const", "")
	}
	return idx.findMember(classFQN, name, "const", make(map[string]bool))
}

func (idx *Index) findMember(classFQN, name, kind string, visited map[string]bool) *Symbol {
	fqnKey := strings.ToLower(trimFQN(classFQN))
	if fqnKey == "" || visited[fqnKey] {
		return nil
	}
	visited[fqnKey] = true

	if ts := idx.FindType(classFQN); ts != nil {
		// Implicit PHP 8.1 enum methods.
		if kind == "method" && ts.IsEnum {
			if name == "cases" {
				return &Symbol{
					Name:      "cases",
					FQN:       ts.FQN + "::cases",
					Container: ts.FQN,
					Kind:      lsp.SymbolMethod,
					Detail:    "cases(): array",
					Doc:       "Returns a list of all enum cases.",
					IsStatic:  true,
					IsBuiltin: true,
				}
			}
			if ts.IsBackedEnum && (name == "from" || name == "tryfrom") {
				mName := "from"
				detail := "from(int|string $value): static"
				doc := "Maps a scalar to an enum instance or throws ValueError."
				if name == "tryfrom" {
					mName = "tryFrom"
					detail = "tryFrom(int|string $value): ?static"
					doc = "Maps a scalar to an enum instance or returns null."
				}
				return &Symbol{
					Name:       mName,
					FQN:        ts.FQN + "::" + mName,
					Container:  ts.FQN,
					Kind:       lsp.SymbolMethod,
					Detail:     detail,
					Doc:        doc,
					ObjectType: "static",
					Params:     []ParamInfo{{Name: "value", Label: "int|string $value"}},
					IsStatic:   true,
					IsBuiltin:  true,
				}
			}
		}
	}

	ts := idx.FindType(classFQN)
	if ts == nil {
		return nil
	}

	switch kind {
	case "method":
		if sym, ok := ts.Methods[name]; ok {
			return sym
		}
	case "property":
		if sym := ts.Properties[name]; sym != nil {
			return sym
		}
		if field := ts.ModelFields[name]; field != nil && idx.IsModel(ts.FQN) {
			return idx.castProperty(field)
		}
	case "const":
		if sym, ok := ts.Constants[name]; ok {
			return sym
		}
	}

	alias := ts.TraitAliases[name]
	for _, traitFQN := range ts.Traits {
		source := name
		if kind == "method" && alias.Source != "" {
			if alias.Trait != "" && !strings.EqualFold(alias.Trait, traitFQN) {
				continue
			}
			source = alias.Source
		}
		if sym := idx.findMember(traitFQN, source, kind, visited); sym != nil {
			if kind == "method" && alias.Source != "" {
				m := *sym
				m.Detail = strings.Replace(m.Detail, m.Name+"(", alias.Name+"(", 1)
				m.Name, m.Container, m.FQN = alias.Name, ts.FQN, ts.FQN+"::"+alias.Name
				if alias.Visibility != "" {
					m.Visibility = alias.Visibility
				}
				sym = &m
			}
			// A trait is composed into the using class. Keep its declaration
			// location, but bind self/parent there, even for inherited calls.
			if !ts.IsTrait && (sym.ObjectType == "self" || sym.ObjectType == "parent") {
				member := *sym
				member.ObjectType = ts.FQN
				if sym.ObjectType == "parent" {
					member.ObjectType = ts.Parent
				}
				return &member
			}
			return sym
		}
	}
	if ts.Parent != "" {
		if sym := idx.findMember(ts.Parent, name, kind, visited); sym != nil {
			return sym
		}
	}
	for _, iface := range ts.Interfaces {
		if sym := idx.findMember(iface, name, kind, visited); sym != nil {
			return sym
		}
	}
	return nil
}

func (idx *Index) derivesFrom(child, parent string) bool {
	seen := make(map[string]bool)
	for child != "" && !seen[child] {
		if strings.EqualFold(child, parent) {
			return true
		}
		seen[child] = true
		ts := idx.FindType(child)
		if ts == nil {
			break
		}
		child = ts.Parent
	}
	return false
}

// AnonymousScope marks a child scope without granting access to private parent members.
const AnonymousScope = "@anonymous:"

// CollectMembers gathers members accessible from the caller's class scope.
func (idx *Index) CollectMembers(classFQN, caller string) (methods, props, consts []*Symbol) {
	visited := make(map[string]bool)
	seenM := make(map[string]bool)
	seenP := make(map[string]bool)
	seenC := make(map[string]bool)

	var walk func(fqn, owner string)
	walk = func(fqn, owner string) {
		k := strings.ToLower(trimFQN(fqn))
		if k == "" || visited[k] {
			return
		}
		visited[k] = true
		ts := idx.FindType(fqn)
		if ts == nil {
			return
		}
		same := strings.EqualFold(caller, owner)
		scope := strings.TrimPrefix(caller, AnonymousScope)
		protected := scope != "" && (same || idx.derivesFrom(scope, owner) || idx.derivesFrom(owner, scope))
		visible := func(s *Symbol) bool {
			switch s.Visibility {
			case "private":
				return same
			case "protected":
				return protected
			}
			return true
		}
		for mk, m := range ts.Methods {
			if !seenM[mk] && visible(m) {
				seenM[mk] = true
				methods = append(methods, m)
			}
		}
		for mk := range ts.TraitAliases {
			if !seenM[mk] {
				if m := idx.findMember(fqn, mk, "method", map[string]bool{}); m != nil && visible(m) {
					seenM[mk] = true
					methods = append(methods, m)
				}
			}
		}
		for pk, p := range ts.Properties {
			if !seenP[pk] && visible(p) {
				seenP[pk] = true
				props = append(props, p)
			}
		}
		if len(ts.ModelFields) > 0 && idx.IsModel(ts.FQN) {
			for pk, p := range ts.ModelFields {
				if !seenP[pk] {
					seenP[pk] = true
					props = append(props, idx.castProperty(p))
				}
			}
		}
		for ck, c := range ts.Constants {
			if !seenC[ck] && visible(c) {
				seenC[ck] = true
				consts = append(consts, c)
			}
		}
		if ts.IsEnum {
			if !seenM["cases"] {
				seenM["cases"] = true
				methods = append(methods, idx.FindMethod(ts.FQN, "cases"))
			}
			if ts.IsBackedEnum {
				for _, em := range []string{"from", "tryFrom"} {
					lk := strings.ToLower(em)
					if !seenM[lk] {
						seenM[lk] = true
						methods = append(methods, idx.FindMethod(ts.FQN, em))
					}
				}
			}
		}
		for _, t := range ts.Traits {
			walk(t, owner)
		}
		if ts.Parent != "" {
			walk(ts.Parent, ts.Parent)
		}
		for _, iface := range ts.Interfaces {
			walk(iface, iface)
		}
	}
	walk(classFQN, classFQN)
	return methods, props, consts
}

func (idx *Index) IndexedURIs() []string {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	uris := make([]string, 0, len(idx.files))
	for uri := range idx.files {
		uris = append(uris, uri)
	}
	return uris
}

func (idx *Index) AllTypes() []*TypeSymbol {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	out := make([]*TypeSymbol, 0, len(idx.typesByFQN))
	for _, ts := range idx.typesByFQN {
		out = append(out, ts)
	}
	return out
}

func (idx *Index) AllFunctions() []*Symbol {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	out := make([]*Symbol, 0, len(idx.funcsByFQN))
	for _, fn := range idx.funcsByFQN {
		out = append(out, fn)
	}
	return out
}

func (idx *Index) AllConsts() []*Symbol {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	out := make([]*Symbol, 0, len(idx.constsByFQN))
	for _, cn := range idx.constsByFQN {
		out = append(out, cn)
	}
	return out
}

// SearchSymbols returns workspace symbols matching query (case-insensitive substring).
func (idx *Index) SearchSymbols(query string, limit int) []lsp.SymbolInformation {
	return idx.SearchSymbolsContext(context.Background(), query, limit)
}

func (idx *Index) SearchSymbolsContext(ctx context.Context, query string, limit int) []lsp.SymbolInformation {
	if limit <= 0 {
		limit = 100
	}
	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]lsp.SymbolInformation, 0)

	for _, ts := range idx.AllTypes() {
		if ctx.Err() != nil {
			return nil
		}
		if matchQuery(q, ts.Name, ts.FQN) {
			out = append(out, toSymbolInfo(ts.Symbol))
		}
		for _, m := range ts.Methods {
			if matchQuery(q, m.Name, m.FQN) {
				out = append(out, toSymbolInfo(*m))
			}
		}
		for _, c := range ts.Constants {
			if matchQuery(q, c.Name, c.FQN) {
				out = append(out, toSymbolInfo(*c))
			}
		}
		if len(out) >= limit*2 {
			break
		}
	}
	for _, fn := range idx.AllFunctions() {
		if ctx.Err() != nil {
			return nil
		}
		if matchQuery(q, fn.Name, fn.FQN) {
			out = append(out, toSymbolInfo(*fn))
		}
	}
	for _, cn := range idx.AllConsts() {
		if ctx.Err() != nil {
			return nil
		}
		if matchQuery(q, cn.Name, cn.FQN) {
			out = append(out, toSymbolInfo(*cn))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if q != "" {
			ie := strings.EqualFold(out[i].Name, q)
			je := strings.EqualFold(out[j].Name, q)
			if ie != je {
				return ie
			}
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func matchQuery(q, name, fqn string) bool {
	if q == "" {
		return true
	}
	return strings.Contains(strings.ToLower(name), q) || strings.Contains(strings.ToLower(fqn), q)
}

func toSymbolInfo(s Symbol) lsp.SymbolInformation {
	return lsp.SymbolInformation{
		Name:          s.Name,
		Kind:          s.Kind,
		ContainerName: s.Container,
		Location: lsp.Location{
			URI:   s.URI,
			Range: s.SelectionRange,
		},
	}
}

// ReferenceCandidates is a conservative prefilter. The caller still resolves
// each candidate against the AST to reject comments and unrelated symbols.
func (idx *Index) ReferenceCandidates(name string) []string {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	files := idx.byName[nameKey(name)]
	out := make([]string, 0, len(files))
	for key := range files {
		out = append(out, key)
	}
	return out
}

func (idx *Index) MemberCandidates(name string) []string {
	key := nameKey(name)
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	var out []string
	for uri := range idx.byName[key] {
		if file := idx.files[uri]; file != nil && slices.Contains(file.MemberNames, key) {
			out = append(out, uri)
		}
	}
	return out
}

func (idx *Index) tryLoadPSR4(fqn string) bool {
	return idx.visitClassPaths(fqn, idx.loadFileByPath)
}

// Use the same Composer resolution order for lazy loads and scan priorities.
func (idx *Index) visitClassPaths(fqn string, visit func(string) bool) bool {
	// 1. Check exact Composer vendor classmap first (O(1)).
	if filePath, ok := idx.cfg.Classmap[strings.ToLower(trimFQN(fqn))]; ok {
		if visit(filePath) {
			return true
		}
	}

	// 2. Fallback to PSR-4 (project + vendor autoload_psr4.php).
	if len(idx.cfg.PSR4) == 0 {
		return false
	}
	var bestPrefix string
	for prefix := range idx.cfg.PSR4 {
		if prefix == "" || strings.HasPrefix(fqn, prefix) {
			if len(prefix) > len(bestPrefix) {
				bestPrefix = prefix
			}
		}
	}
	dirs, ok := idx.cfg.PSR4[bestPrefix]
	if !ok {
		return false
	}
	rel := strings.TrimPrefix(fqn, bestPrefix)
	relPath := filepath.FromSlash(strings.ReplaceAll(rel, `\`, "/")) + ".php"
	for _, dir := range dirs {
		if visit(filepath.Join(dir, relPath)) {
			return true
		}
	}
	return false
}

func (idx *Index) loadFileByPath(full string) bool {
	if idx.excludedPath(full) {
		return false
	}
	// An indexed file may contain newer, unsaved text. Never restore its
	// disk version just because a lookup missed a renamed class.
	uri := config.PathToURI(full)
	revision, exists := idx.diskRevision(uri)
	if exists {
		return false
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return false
	}
	parser := tree_sitter.NewParser()
	defer parser.Close()
	if err := parser.SetLanguage(tree_sitter.NewLanguage(tree_sitter_php.LanguagePHP())); err != nil {
		return false
	}
	tree := parser.Parse(data, nil)
	if tree == nil {
		return false
	}
	defer tree.Close()
	symbols := idx.extractFileSymbols(uri, data, document.NewLineIndex(data), tree.RootNode(), idx.positionEncoding())
	return idx.publishDisk(uri, revision, symbols)
}

func (idx *Index) extractFileSymbols(uri string, src []byte, lines *document.LineIndex, root *tree_sitter.Node, enc document.Encoding) *fileSymbols {
	out := &fileSymbols{}
	out.Names, out.MemberNames = referenceNames(src)
	sc := NewFileScope()
	extractScopeDecls(root, uri, src, lines, enc, sc, out)
	if !strings.Contains(uri, "/vendor/") {
		out.collectArguments(root, src, sc)
		if idx.cfg.RootPath != "" {
			out.LaravelKeys = idx.phpKeys(uri, src, lines, root, enc, sc)
		}
	}
	if strings.HasSuffix(uri, "/bootstrap/app.php") {
		var app TypeSymbol
		app.readBindings(root, src, sc, "$app")
		out.Bootstrap = app.Bindings
	}
	return out
}

func extractScopeDecls(n *tree_sitter.Node, uri string, src []byte, lines *document.LineIndex, enc document.Encoding, sc *FileScope, out *fileSymbols) {
	for i := uint(0); i < n.NamedChildCount(); i++ {
		c := n.NamedChild(i)
		if c == nil {
			continue
		}
		switch c.Kind() {
		case "namespace_definition":
			ns := ""
			if nameNode := c.ChildByFieldName("name"); nameNode != nil {
				ns = trimFQN(nameNode.Utf8Text(src))
			}
			body := c.ChildByFieldName("body")
			if body == nil {
				sc.Namespace = ns
				sc.ClassAliases = nil
				sc.ClassImports = make(map[string]string)
				sc.FunctionImports = make(map[string]string)
				sc.ConstImports = make(map[string]string)
			} else {
				sub := NewFileScope()
				sub.Namespace = ns
				extractScopeDecls(body, uri, src, lines, enc, sub, out)
			}
		case "namespace_use_declaration":
			sc.AddImports(c, src)
		case "class_declaration", "interface_declaration", "trait_declaration", "enum_declaration":
			if ts := extractTypeSymbol(c, uri, src, lines, enc, sc); ts != nil {
				out.Types = append(out.Types, ts)
			}
		case "if_statement":
			if helper := guardedFunction(c, src, sc); helper != nil {
				if fn := extractFuncSymbol(helper, uri, src, lines, enc, sc); fn != nil {
					out.Functions = append(out.Functions, fn)
				}
			}
		case "function_definition":
			if fn := extractFuncSymbol(c, uri, src, lines, enc, sc); fn != nil {
				out.Functions = append(out.Functions, fn)
			}
		case "const_declaration":
			for j := uint(0); j < c.NamedChildCount(); j++ {
				elem := c.NamedChild(j)
				if elem == nil || elem.Kind() != "const_element" || elem.NamedChildCount() == 0 {
					continue
				}
				nameNode := elem.NamedChild(0)
				name := nameNode.Utf8Text(src)
				fqn := qualify(sc.Namespace, name)
				out.Consts = append(out.Consts, &Symbol{
					Name:           name,
					FQN:            fqn,
					Container:      sc.Namespace,
					Kind:           lsp.SymbolConstant,
					Detail:         "const " + name,
					Initializer:    InitializerPreview(elem.NamedChild(1), src),
					Doc:            PrecedingPHPDoc(c, src),
					URI:            uri,
					Range:          lines.RangeFromNode(elem, enc),
					SelectionRange: lines.RangeFromNode(nameNode, enc),
				})
			}
		}
	}
}

// Only index a fallback helper when the name in the negative guard
// agrees with the declaration. Other conditional functions may not exist.
func guardedFunction(n *tree_sitter.Node, src []byte, sc *FileScope) *tree_sitter.Node {
	cond, body := n.ChildByFieldName("condition"), n.ChildByFieldName("body")
	if cond == nil || body == nil || cond.NamedChildCount() != 1 {
		return nil
	}
	neg := cond.NamedChild(0)
	if neg.Kind() != "unary_op_expression" || neg.Child(0).Kind() != "!" || neg.NamedChildCount() != 1 {
		return nil
	}
	call := neg.NamedChild(0)
	fn := call.ChildByFieldName("function")
	if call.Kind() != "function_call_expression" || fn == nil || !strings.EqualFold(strings.TrimPrefix(fn.Utf8Text(src), "\\"), "function_exists") {
		return nil
	}
	guard := strings.TrimPrefix(ArgumentKey(call, 0, src, sc), "\\")
	for i := uint(0); i < body.NamedChildCount(); i++ {
		decl := body.NamedChild(i)
		if decl.Kind() != "function_definition" {
			continue
		}
		if name := decl.ChildByFieldName("name"); name != nil && strings.EqualFold(guard, qualify(sc.Namespace, name.Utf8Text(src))) {
			return decl
		}
	}
	return nil
}

// InitializerPreview bounds the display text without evaluating the expression.
func InitializerPreview(value *tree_sitter.Node, src []byte) string {
	if value == nil || value.Kind() == "comment" || value.IsMissing() {
		return ""
	}
	if value.EndByte()-value.StartByte() <= 100 {
		raw := value.Utf8Text(src)
		if !strings.ContainsAny(raw, "\r\n") && !strings.Contains(raw, "```") {
			return raw
		}
	}
	if value.Kind() == "array_creation_expression" {
		return "[…]"
	}
	return "…"
}

func extractTypeSymbol(n *tree_sitter.Node, uri string, src []byte, lines *document.LineIndex, enc document.Encoding, sc *FileScope) *TypeSymbol {
	nameNode := n.ChildByFieldName("name")
	if nameNode == nil {
		return nil
	}
	name := nameNode.Utf8Text(src)
	fqn := qualify(sc.Namespace, name)

	kind := lsp.SymbolClass
	kw := "class"
	switch n.Kind() {
	case "interface_declaration":
		kind = lsp.SymbolInterface
		kw = "interface"
	case "trait_declaration":
		kind = lsp.SymbolClass
		kw = "trait"
	case "enum_declaration":
		kind = lsp.SymbolEnum
		kw = "enum"
	}

	ts := &TypeSymbol{
		Symbol: Symbol{
			Name:           name,
			FQN:            fqn,
			Container:      sc.Namespace,
			Kind:           kind,
			IsFinal:        hasChildKind(n, "final_modifier"),
			IsAbstract:     hasChildKind(n, "abstract_modifier") || kind == lsp.SymbolInterface,
			Detail:         kw + " " + fqn,
			Doc:            PrecedingPHPDoc(n, src),
			URI:            uri,
			Range:          lines.RangeFromNode(n, enc),
			SelectionRange: lines.RangeFromNode(nameNode, enc),
		},
		Incomplete:    n.HasError(),
		AllowsDynamic: sc.HasAttribute(n, src, "AllowDynamicProperties"),
		IsEnum:        n.Kind() == "enum_declaration",
		IsTrait:       n.Kind() == "trait_declaration",
		Methods:       make(map[string]*Symbol),
		Properties:    make(map[string]*Symbol),
		Constants:     make(map[string]*Symbol),
	}

	for i := uint(0); i < n.NamedChildCount(); i++ {
		c := n.NamedChild(i)
		if c == nil {
			continue
		}
		switch c.Kind() {
		case "readonly_modifier":
			ts.IsReadonly = true
		case "primitive_type":
			if ts.IsEnum {
				ts.IsBackedEnum = true
				ts.EnumBacking = c.Utf8Text(src)
			}
		case "base_clause":
			for j := uint(0); j < c.NamedChildCount(); j++ {
				if ref := c.NamedChild(j); ref != nil {
					if n.Kind() == "interface_declaration" {
						ts.Interfaces = append(ts.Interfaces, sc.ResolveClass(ref.Utf8Text(src)))
					} else {
						ts.Parent = sc.ResolveClass(ref.Utf8Text(src))
					}
				}
			}
		case "class_interface_clause":
			for j := uint(0); j < c.NamedChildCount(); j++ {
				if ref := c.NamedChild(j); ref != nil {
					ts.Interfaces = append(ts.Interfaces, sc.ResolveClass(ref.Utf8Text(src)))
				}
			}
		}
	}

	body := n.ChildByFieldName("body")
	if body == nil {
		return ts
	}

	var ctor *tree_sitter.Node
	for i := uint(0); i < body.NamedChildCount(); i++ {
		m := body.NamedChild(i)
		if m == nil {
			continue
		}
		switch m.Kind() {
		case "use_declaration":
			for j := uint(0); j < m.NamedChildCount(); j++ {
				ref := m.NamedChild(j)
				if ref == nil {
					continue
				}
				if ref.Kind() == "use_list" {
					for k := uint(0); k < ref.NamedChildCount(); k++ {
						clause := ref.NamedChild(k)
						if clause.Kind() != "use_as_clause" || clause.NamedChildCount() < 2 {
							continue
						}
						alias := clause.NamedChild(clause.NamedChildCount() - 1)
						source := clause.NamedChild(0)
						var trait string
						if source.Kind() == "class_constant_access_expression" && source.NamedChildCount() >= 2 {
							trait = sc.ResolveClass(source.NamedChild(0).Utf8Text(src))
							source = source.NamedChild(source.NamedChildCount() - 1)
						}
						if alias.Kind() == "visibility_modifier" {
							if ts.TraitVisibility == nil {
								ts.TraitVisibility = map[string]string{}
							}
							ts.TraitVisibility[strings.ToLower(source.Utf8Text(src))] = strings.ToLower(alias.Utf8Text(src))
						}
						if alias.Kind() == "name" {
							if ts.TraitAliases == nil {
								ts.TraitAliases = map[string]TraitAlias{}
							}
							a := TraitAlias{Name: alias.Utf8Text(src), Source: strings.ToLower(source.Utf8Text(src)), Trait: trait}
							if vis := clause.NamedChild(1); vis.Kind() == "visibility_modifier" {
								a.Visibility = strings.ToLower(vis.Utf8Text(src))
							}
							ts.TraitAliases[strings.ToLower(a.Name)] = a
						}
					}
					continue
				}
				ts.Traits = append(ts.Traits, sc.ResolveClass(ref.Utf8Text(src)))
			}
		case "method_declaration":
			mn := m.ChildByFieldName("name")
			if mn == nil {
				continue
			}
			mName := mn.Utf8Text(src)
			if !strings.Contains(uri, "/vendor/") {
				ts.collectContextWrites(m.ChildByFieldName("body"), src)
			}
			mKind := lsp.SymbolMethod
			if strings.EqualFold(mName, "__construct") {
				mKind = lsp.SymbolConstructor
				ctor = m.ChildByFieldName("body")
			}
			doc := PrecedingPHPDoc(m, src)
			result := sc.DeclaredType(m, src, doc, "@return", "")
			var factory *FactoryCall
			if result == "" && m.ChildByFieldName("return_type") == nil && DocType(doc, "@return", "") == "" {
				result, factory = sc.methodBodyType(m.ChildByFieldName("body"), src)
			} else if result != "" && m.ChildByFieldName("return_type") == nil {
				// A documented base class can hide optional methods of the actual handlers.
				inferred, f := sc.methodBodyType(m.ChildByFieldName("body"), src)
				if inferred == "static" && strings.EqualFold(DocType(doc, "@return", ""), "this") {
					result = "static"
				}
				if f != nil && strings.Contains(f.Classes, "|") {
					factory = f
				}
			}
			// Narrow only a declared base type or a factory without a return annotation.
			baseReturn := result == "self" || strings.EqualFold(result, fqn)
			untyped := result == "" && m.ChildByFieldName("return_type") == nil && DocType(doc, "@return", "") == ""
			lateBound := baseReturn && sc.ObjectType(DocType(doc, "@return", "")) == "static"
			if lateBound || (baseReturn || untyped) && hasChildKind(m, "static_modifier") && lateStaticSingleton(m.ChildByFieldName("body"), src) {
				result = "static"
			} else if untyped && hasChildKind(m, "static_modifier") && cachedSelf(m.ChildByFieldName("body"), src) {
				result = "self"
			}
			ts.Methods[strings.ToLower(mName)] = &Symbol{
				ObjectType: result, Factory: factory, ReturnsQuery: result == builder && sc.returnsQuery(m, src),
				Name:             mName,
				FQN:              fqn + "::" + mName,
				Container:        fqn,
				Kind:             mKind,
				IsAbstract:       kind == lsp.SymbolInterface || hasChildKind(m, "abstract_modifier"),
				IsFinal:          hasChildKind(m, "final_modifier"),
				HasDeprecated:    sc.HasAttribute(m, src, "Deprecated"),
				ReturnsReference: hasChildKind(m, "reference_modifier"),
				Detail:           methodSignature(m, mName, src),
				Doc:              doc,
				URI:              uri,
				Range:            lines.RangeFromNode(m, enc),
				SelectionRange:   lines.RangeFromNode(mn, enc),
				Params:           sc.extractParams(m, src),
				NativeType:       sc.NativeType(m.ChildByFieldName("return_type"), src),
				Visibility:       memberVisibility(m, src),
				IsStatic:         hasChildKind(m, "static_modifier"),
			}
			if factory != nil && m.ChildByFieldName("body") != nil {
				if ret := singleReturn(m.ChildByFieldName("body")); ret != nil && ret.Kind() == "scoped_call_expression" {
					factory.Forwards = forwards(ret.ChildByFieldName("arguments"), 0, ts.Methods[strings.ToLower(mName)].Params, src)
				}
			}
			// Index PHP 8.0+ constructor promoted properties.
			if mKind == lsp.SymbolConstructor {
				if params := m.ChildByFieldName("parameters"); params != nil {
					for j := uint(0); j < params.NamedChildCount(); j++ {
						p := params.NamedChild(j)
						if p == nil || p.Kind() != "property_promotion_parameter" {
							continue
						}
						pn := p.ChildByFieldName("name")
						if pn == nil {
							continue
						}
						rawName := pn.Utf8Text(src)
						clean := strings.TrimPrefix(rawName, "$")
						typeTxt := ""
						if pt := p.ChildByFieldName("type"); pt != nil {
							typeTxt = pt.Utf8Text(src) + " "
						}
						ts.Properties[clean] = &Symbol{
							ObjectType:     sc.DeclaredType(p, src, doc, "@param", rawName),
							NativeType:     sc.NativeType(p.ChildByFieldName("type"), src),
							IsPromoted:     true,
							Initializer:    InitializerPreview(p.ChildByFieldName("default_value"), src),
							Name:           rawName,
							FQN:            fqn + "::" + rawName,
							Container:      fqn,
							Kind:           lsp.SymbolProperty,
							Detail:         typeTxt + rawName,
							Doc:            PrecedingPHPDoc(p, src),
							URI:            uri,
							Range:          lines.RangeFromNode(p, enc),
							SelectionRange: lines.RangeFromNode(pn, enc),
							Visibility:     memberVisibility(p, src),
							IsReadonly:     ts.IsReadonly || hasChildKind(p, "readonly_modifier"),
						}
					}
				}
			}
		case "property_declaration":
			typeTxt := ""
			if pt := m.ChildByFieldName("type"); pt != nil {
				typeTxt = pt.Utf8Text(src) + " "
			}
			isRO := ts.IsReadonly || hasChildKind(m, "readonly_modifier")
			isStatic := hasChildKind(m, "static_modifier")
			doc := PrecedingPHPDoc(m, src)
			for j := uint(0); j < m.NamedChildCount(); j++ {
				pe := m.NamedChild(j)
				if pe == nil || pe.Kind() != "property_element" {
					continue
				}
				pn := pe.ChildByFieldName("name")
				if pn == nil {
					continue
				}
				rawName := pn.Utf8Text(src)
				clean := strings.TrimPrefix(rawName, "$")
				var classString string
				if isStatic {
					classString = ClassLiteral(pe.NamedChild(1), src, sc)
				}
				ts.Properties[clean] = &Symbol{
					ClassString:    classString,
					Initializer:    InitializerPreview(pe.ChildByFieldName("default_value"), src),
					NativeType:     sc.NativeType(m.ChildByFieldName("type"), src),
					ObjectType:     sc.DeclaredType(m, src, doc, "@var", ""),
					Name:           rawName,
					FQN:            fqn + "::" + rawName,
					Container:      fqn,
					Kind:           lsp.SymbolProperty,
					Detail:         typeTxt + rawName,
					Doc:            doc,
					URI:            uri,
					Range:          lines.RangeFromNode(pe, enc),
					SelectionRange: lines.RangeFromNode(pn, enc),
					Visibility:     memberVisibility(m, src),
					IsReadonly:     isRO,
					IsStatic:       isStatic,
				}
			}
		case "const_declaration":
			typeTxt := ""
			if ct := m.ChildByFieldName("type"); ct != nil {
				typeTxt = ct.Utf8Text(src) + " "
			}
			doc := PrecedingPHPDoc(m, src)
			for j := uint(0); j < m.NamedChildCount(); j++ {
				ce := m.NamedChild(j)
				if ce == nil || ce.Kind() != "const_element" || ce.NamedChildCount() == 0 {
					continue
				}
				cn := ce.NamedChild(0)
				cName := cn.Utf8Text(src)
				ts.Constants[cName] = &Symbol{
					Name:           cName,
					LiteralKey:     constantKey(ce.NamedChild(1), src),
					Initializer:    InitializerPreview(ce.NamedChild(1), src),
					IsFinal:        hasChildKind(m, "final_modifier"),
					FQN:            fqn + "::" + cName,
					HasDeprecated:  sc.HasAttribute(m, src, "Deprecated"),
					Container:      fqn,
					Kind:           lsp.SymbolConstant,
					Visibility:     memberVisibility(m, src),
					Detail:         "const " + typeTxt + cName,
					Doc:            doc,
					URI:            uri,
					Range:          lines.RangeFromNode(ce, enc),
					SelectionRange: lines.RangeFromNode(cn, enc),
				}
			}
		case "enum_case":
			cn := m.ChildByFieldName("name")
			if cn == nil {
				continue
			}
			cName := cn.Utf8Text(src)
			detail := "case " + cName
			if val := m.ChildByFieldName("value"); val != nil {
				detail += " = " + val.Utf8Text(src)
			}
			ts.Constants[cName] = &Symbol{
				Name:           cName,
				FQN:            fqn + "::" + cName,
				Container:      fqn,
				Kind:           lsp.SymbolEnumMember,
				HasDeprecated:  sc.HasAttribute(m, src, "Deprecated"),
				ObjectType:     fqn,
				Detail:         detail,
				Doc:            PrecedingPHPDoc(m, src),
				URI:            uri,
				Range:          lines.RangeFromNode(m, enc),
				SelectionRange: lines.RangeFromNode(cn, enc),
			}
		}
	}

	if ctor != nil {
		ts.inferConstructorProperties(ctor, src, sc)
	}
	classBody := body.Utf8Text(src)
	if len(ts.Constants) > 0 && strings.Contains(classBody, "::class") {
		ts.inferTables(body, src, sc)
	}
	if strings.Contains(classBody, "callable") {
		ts.inferCallbacks(body, src, sc)
	}
	if ts.Methods["__call"] != nil || strings.Contains(classBody, "new (self::$") {
		ts.inferDispatch(body, src, sc)
	}
	ts.Templates = sc.templates(ts.Doc)
	ts.extractLaravel(n, body, src, lines, enc, sc)
	sc.attachGenerics(ts)
	return ts
}

func extractFuncSymbol(n *tree_sitter.Node, uri string, src []byte, lines *document.LineIndex, enc document.Encoding, sc *FileScope) *Symbol {
	nn := n.ChildByFieldName("name")
	if nn == nil {
		return nil
	}
	name := nn.Utf8Text(src)
	fqn := qualify(sc.Namespace, name)
	doc := PrecedingPHPDoc(n, src)
	sym := &Symbol{
		ObjectType:     sc.DeclaredType(n, src, doc, "@return", ""),
		Name:           name,
		FQN:            fqn,
		Container:      sc.Namespace,
		Kind:           lsp.SymbolFunction,
		HasDeprecated:  sc.HasAttribute(n, src, "Deprecated"),
		Detail:         "function " + methodSignature(n, fqn, src),
		Doc:            doc,
		URI:            uri,
		Range:          lines.RangeFromNode(n, enc),
		SelectionRange: lines.RangeFromNode(nn, enc),
		Params:         sc.extractParams(n, src),
		NativeType:     sc.NativeType(n.ChildByFieldName("return_type"), src),
	}
	sc.attachSignature(sym, nil, "@return")
	return sym
}

func (sc *FileScope) extractParams(n *tree_sitter.Node, src []byte) []ParamInfo {
	params := n.ChildByFieldName("parameters")
	if params == nil {
		return nil
	}
	var out []ParamInfo
	for i := uint(0); i < params.NamedChildCount(); i++ {
		p := params.NamedChild(i)
		if p == nil {
			continue
		}
		pn := p.ChildByFieldName("name")
		if pn == nil {
			continue
		}
		label := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(p.Utf8Text(src), "\r\n", " "), "\n", " "))
		out = append(out, ParamInfo{
			Name:        strings.TrimPrefix(pn.Utf8Text(src), "$"),
			Label:       label,
			NativeType:  sc.ParameterType(p, src),
			Variadic:    p.Kind() == "variadic_parameter",
			Optional:    p.ChildByFieldName("default_value") != nil,
			ByReference: p.ChildByFieldName("reference_modifier") != nil,
		})
		if param := &out[len(out)-1]; param.ByReference && !param.Variadic {
			param.Output = sc.referenceOutput(n, src, pn.Utf8Text(src))
		}
	}
	return out
}

func memberVisibility(n *tree_sitter.Node, src []byte) string {
	for i := uint(0); i < n.NamedChildCount(); i++ {
		c := n.NamedChild(i)
		if c.Kind() == "visibility_modifier" {
			return strings.ToLower(c.Utf8Text(src))
		}
	}
	return "public"
}

func hasChildKind(n *tree_sitter.Node, kind string) bool {
	for i := uint(0); i < n.NamedChildCount(); i++ {
		if c := n.NamedChild(i); c != nil && c.Kind() == kind {
			return true
		}
	}
	return false
}

func methodSignature(n *tree_sitter.Node, name string, src []byte) string {
	var b strings.Builder
	b.WriteString(name)
	if p := n.ChildByFieldName("parameters"); p != nil {
		txt := strings.ReplaceAll(strings.ReplaceAll(p.Utf8Text(src), "\r\n", " "), "\n", " ")
		b.WriteString(txt)
	} else {
		b.WriteString("()")
	}
	if r := n.ChildByFieldName("return_type"); r != nil {
		b.WriteString(": ")
		b.WriteString(r.Utf8Text(src))
	}
	return b.String()
}

func qualify(ns, name string) string {
	if ns == "" {
		return name
	}
	return ns + `\` + name
}

// PrecedingPHPDoc returns the cleaned /** ... */ docblock immediately preceding node n, if any.
func PrecedingPHPDoc(n *tree_sitter.Node, src []byte) string {
	if n == nil {
		return ""
	}
	for prev := n.PrevSibling(); prev != nil; prev = prev.PrevSibling() {
		k := prev.Kind()
		if k == "attribute_list" {
			continue
		}
		if k == "comment" {
			raw := prev.Utf8Text(src)
			if strings.HasPrefix(raw, "/**") {
				return cleanPHPDoc(raw)
			}
		}
		break
	}
	return ""
}

func cleanPHPDoc(raw string) string {
	raw = strings.TrimPrefix(raw, "/**")
	raw = strings.TrimSuffix(raw, "*/")
	lines := strings.Split(raw, "\n")
	cleaned := make([]string, 0, len(lines))
	for _, l := range lines {
		l = strings.TrimSpace(l)
		l = strings.TrimPrefix(l, "*")
		l = strings.TrimSpace(l)
		cleaned = append(cleaned, l)
	}
	return strings.TrimSpace(strings.Join(cleaned, "\n"))
}

func (sc *FileScope) HasAttribute(node *tree_sitter.Node, src []byte, expected string) bool {
	for i := uint(0); i < node.NamedChildCount(); i++ {
		c := node.NamedChild(i)
		if c == nil || c.Kind() != "attribute_list" {
			continue
		}
		for j := uint(0); j < c.NamedChildCount(); j++ {
			grp := c.NamedChild(j)
			if grp == nil || grp.Kind() != "attribute_group" {
				continue
			}
			for k := uint(0); k < grp.NamedChildCount(); k++ {
				attr := grp.NamedChild(k)
				if attr == nil || attr.Kind() != "attribute" || attr.NamedChildCount() == 0 {
					continue
				}
				name := sc.ResolveClass(attr.NamedChild(0).Utf8Text(src))
				if strings.EqualFold(name, expected) {
					return true
				}
			}
		}
	}
	return false
}

// EditorDeclarations returns immutable declarations owned by this file.
// Never include virtual methods with a PHPDoc range instead of a body.
func (idx *Index) EditorDeclarations(uri string) []*Symbol {
	idx.mu.RLock()
	file := idx.files[document.NormalizeURI(uri)]
	idx.mu.RUnlock()
	if file == nil {
		return nil
	}
	out := append([]*Symbol(nil), file.Functions...)
	for _, t := range file.Types {
		out = append(out, &t.Symbol)
		for _, m := range t.Methods {
			if !m.Virtual {
				out = append(out, m)
			}
		}
	}
	return out
}
