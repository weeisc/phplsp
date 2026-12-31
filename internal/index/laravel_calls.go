package index

import (
	"slices"
	"strings"

	"github.com/weeisc/phplsp/internal/lsp"
)

func (idx *Index) castProperty(field *Symbol) *Symbol {
	if !field.ClassCast {
		return field
	}
	class := idx.FindType(field.ObjectType)
	if class == nil || class.IsEnum {
		return field
	}
	if getter := idx.FindMethod(class.FQN, "get"); getter != nil {
		resolved := *field
		resolved.ObjectType = getter.ObjectType
		typ := getter.ObjectType
		if typ == "" {
			typ = "mixed"
		}
		resolved.Detail = typ + " " + field.Name
		return &resolved
	}
	return field
}

func (idx *Index) facadeTarget(class string) string {
	ts := idx.FindType(class)
	if ts == nil || ts.Accessor == "" || !idx.derivesFrom(class, facadeClass) {
		return ""
	}
	return idx.BoundType(ts.Accessor)
}

const (
	lockProvider      = "Illuminate\\Contracts\\Cache\\LockProvider"
	RedisCache        = "Illuminate\\Contracts\\Cache\\Repository<" + lockProvider + ">"
	connection        = "Illuminate\\Database\\Connection"
	databaseFacade    = "Illuminate\\Support\\Facades\\DB"
	JoinClause        = "Illuminate\\Database\\Query\\JoinClause"
	baseBuilder       = "Illuminate\\Database\\Query\\Builder"
	SupportCollection = "Illuminate\\Support\\Collection"
)

func ModelQuery(model string) string { return builder + "<" + model + ">" }

func IsModelQuery(typ string) bool { return strings.HasPrefix(typ, builder+"<") }

func IsQuery(typ string) bool {
	return typ == baseBuilder || typ == builder || IsModelQuery(typ)
}

// Keep the query's model argument separate from its concrete builder class.
func (idx *Index) queryClass(model string) string {
	if model != "" {
		factory := idx.findMember(model, "neweloquentbuilder", "method", make(map[string]bool))
		if factory != nil && idx.derivesFrom(factory.ObjectType, builder) {
			return factory.ObjectType
		}
	}
	return builder
}

func (idx *Index) receiverClass(typ string) (base, model string) {
	base, arg, _ := strings.Cut(typ, "<")
	if base == builder {
		model = strings.TrimSuffix(arg, ">")
		return idx.queryClass(model), model
	}
	return base, ""
}

// Laravel supplies the first scope parameter. Keep the declaration location
// but expose only the caller's parameters in signatures and inlay hints.
func localScope(m *Symbol, model string, static bool) *Symbol {
	if m == nil || m.Visibility != "public" || m.IsStatic || !strings.HasPrefix(m.Name, "scope") || len(m.Name) <= 5 || len(m.Params) == 0 {
		return nil
	}
	scope := *m
	scope.Name = strings.ToLower(m.Name[5:6]) + m.Name[6:]
	scope.IsStatic = static
	scope.Virtual = true
	scope.Params = m.Params[1:]
	labels := make([]string, len(scope.Params))
	for i, p := range scope.Params {
		labels[i] = p.Label
	}
	scope.ObjectType = ModelQuery(model)
	scope.Detail = scope.Name + "(" + strings.Join(labels, ", ") + "): " + scope.ObjectType
	return &scope
}

func (idx *Index) scope(model, key string, static bool) *Symbol {
	if model == "" {
		return nil
	}
	return localScope(idx.findMember(model, "scope"+key, "method", make(map[string]bool)), model, static)
}

func (idx *Index) forwardedMethod(target, key string) *Symbol {
	if target == "" {
		return nil
	}
	m := idx.findMember(target, key, "method", make(map[string]bool))
	if m == nil || m.Visibility != "public" || m.Kind == lsp.SymbolConstructor {
		return nil
	}
	copy := *m
	copy.IsStatic = true
	return &copy
}

func (idx *Index) laravelMethod(class, name string) *Symbol {
	key := strings.ToLower(name)
	base, model := idx.receiverClass(class)
	sym := idx.findMember(base, key, "method", make(map[string]bool))
	if sym != nil && !sym.Virtual {
		return sym
	}
	if sym == nil && class == RedisCache {
		return idx.findMember(lockProvider, key, "method", make(map[string]bool))
	}
	if sym == nil {
		if macro := idx.macrosFor(base)[key]; macro != nil {
			return macro
		}
	}
	isModel := model == "" && base != builder && idx.IsModel(base)
	if model != "" {
		if scope := idx.scope(model, key, false); scope != nil {
			return scope
		}
	} else if isModel {
		if scope := idx.scope(base, key, true); scope != nil {
			return scope
		}
		if m := idx.forwardedMethod(idx.queryClass(base), key); m != nil {
			return m
		}
	} else if m := idx.forwardedMethod(idx.facadeTarget(base), key); m != nil {
		if sym != nil && m.ObjectType == "" {
			m.ObjectType = sym.ObjectType
		}
		return m
	}
	// Eloquent forwards unresolved calls to its underlying query builder.
	if model != "" || idx.derivesFrom(base, builder) || isModel {
		if m := idx.forwardedMethod(baseBuilder, key); m != nil {
			m.IsStatic = isModel
			return m
		}
	}
	return sym
}

var fluentCalls = []string{
	"where", "whereIn", "whereJsonContains", "orWhere", "whereNull", "whereNotNull", "whereNotIn",
	"whereRaw", "whereBetween", "whereColumn", "orWhereColumn", "orderBy", "orderByDesc",
	"latest", "limit", "offset", "select", "selectRaw", "addSelect", "groupBy", "join", "leftJoin", "joinSub",
	"distinct", "lockForUpdate", "when", "clone", "useWritePdo", "from", "leftJoinSub",
}
var queryCalls = append(fluentCalls, "get", "first", "find", "pluck", "getConnection", "update", "insert", "insertGetId", "delete", "upsert", "value", "count", "exists")
var connectionCalls = []string{"transaction", "transactionLevel", "beginTransaction", "commit", "rollBack", "select", "update", "insert", "delete", "table"}
var builderCalls = append(slices.Clone(queryCalls), "getModel", "with", "findOrFail", "firstOrFail", "create", "firstOrCreate", "firstOrNew", "updateOrCreate", "toBase")
var modelCalls = append(slices.Clone(builderCalls), "query", "all")
var collectionCalls = []string{"map", "flatMap", "groupBy", "reject", "firstWhere", "where", "sortByDesc", "take", "skip", "reverse", "get", "keys", "chunk", "each", "first", "last", "sole", "find", "filter", "values", "unique", "sortBy", "keyBy", "pluck", "toArray", "all", "count", "isEmpty", "isNotEmpty"}

func isFluent(key string) bool {
	return slices.ContainsFunc(fluentCalls, func(name string) bool { return strings.EqualFold(key, name) })
}

// Terminal operations change the result type. In particular toBase() drops
// Eloquent hydration and pluck() drops the model element type.
func (idx *Index) LaravelResult(receiver, name string) string {
	if parts := SplitType(receiver, '|'); len(parts) > 1 {
		var results []string
		for _, class := range parts {
			result := idx.LaravelResult(class, name)
			if result == "" {
				return ""
			}
			results = append(results, result)
		}
		return MergeTypes(results...)
	}
	key := strings.ToLower(name)
	base, arg, _ := strings.Cut(receiver, "<")
	element := strings.TrimSuffix(arg, ">")
	if base == builder || base == baseBuilder {
		switch key {
		case "paginate":
			return "Illuminate\\Pagination\\LengthAwarePaginator"
		case "simplepaginate":
			return "Illuminate\\Pagination\\Paginator"
		case "getquery":
			if base == builder {
				return baseBuilder
			}
		}
	}
	switch base {
	case databaseFacade, connection:
		if key == "connection" && base == databaseFacade {
			return connection
		}
		if key == "table" {
			return baseBuilder
		}
		return ""
	case JoinClause:
		if key == "on" || key == "oron" || isFluent(key) {
			return JoinClause
		}
		return ""
	case collection, SupportCollection:
		switch key {
		case "first", "last", "sole", "find", "get", "firstwhere":
			return element
		case "filter", "values", "unique", "sortby", "keyby", "reject", "where", "wherenull", "wherenotnull", "wherein", "wherenotin", "sortbydesc", "take", "skip", "reverse", "slice", "shuffle", "sort", "sortdesc", "except", "only":
			return receiver
		case "chunk", "groupby":
			return SupportCollection + "<" + receiver + ">"
		case "each":
			return receiver
		case "all":
			if element != "" {
				return "array<" + element + ">"
			}
		case "pluck", "keys":
			return SupportCollection
		}
		return ""
	case baseBuilder:
		if key == "getconnection" {
			return connection
		}
		if isFluent(key) {
			return receiver
		}
		if key == "get" || key == "pluck" {
			return SupportCollection
		}
		return ""
	case builder:
		if element == "" {
			switch key {
			case "getmodel":
				return modelClass
			case "get", "findmany":
				return collection
			case "pluck":
				return SupportCollection
			case "tobase":
				return baseBuilder
			case "getconnection":
				return connection
			}
			if isFluent(key) || key == "with" {
				return builder
			}
			return ""
		}
		if result := modelResult(element, key); result != "" {
			return result
		}
		if idx.scope(element, key, false) != nil {
			return receiver
		}
		return ""
	default:
		if !idx.IsModel(receiver) {
			if idx.derivesFrom(receiver, builder) {
				if declared := idx.findMember(receiver, key, "method", map[string]bool{}); declared != nil && declared.Container != builder {
					return ""
				}
				result := idx.LaravelResult(builder, key)
				if result == builder {
					return receiver
				}
				return result
			}
			return ""
		}
		element = receiver
		declared := idx.findMember(receiver, key, "method", make(map[string]bool))
		if declared != nil {
			if owner := idx.FindType(declared.Container); owner != nil {
				if target := owner.Relations[key]; target != "" {
					return ModelQuery(target)
				}
			}
			// A model or trait may replace query() or expose another
			// factory with an explicit Eloquent builder return type.
			if idx.derivesFrom(declared.ObjectType, builder) {
				return ModelQuery(receiver)
			}
			if !declared.Virtual && !strings.EqualFold(declared.Container, modelClass) {
				return ""
			}
		} else if idx.scope(receiver, key, true) != nil {
			return ModelQuery(receiver)
		}
	}
	return modelResult(element, key)
}

func modelResult(element, key string) string {
	if isFluent(key) {
		return ModelQuery(element)
	}
	switch key {
	case "query", "newquery", "with":
		return ModelQuery(element)
	case "find", "findorfail", "first", "firstorfail", "create", "firstorcreate", "firstornew", "updateorcreate", "sole":
		return element
	case "get", "all", "findmany":
		return collection + "<" + element + ">"
	case "getmodel":
		return element
	case "getconnection":
		return connection
	case "tobase":
		return baseBuilder
	case "pluck":
		return SupportCollection
	}
	return ""
}

func (idx *Index) CallableMembers(class, caller string, static bool) (methods, props, consts []*Symbol) {
	if CompositeType(class) {
		if caller == "" || idx.TraitReceiver(caller) != class {
			caller = ""
		}
		return idx.compositeMembers(class, caller, static)
	}
	base, model := idx.receiverClass(class)
	if idx.traitHost(caller, base) {
		caller = base
	}
	methods, props, consts = idx.CollectMembers(base, caller)
	seen := map[string]int{}
	for i, m := range methods {
		if m != nil {
			seen[strings.ToLower(m.Name)] = i
		}
	}
	add := func(m *Symbol) {
		if m == nil {
			return
		}
		key := strings.ToLower(m.Name)
		if i, ok := seen[key]; ok {
			if methods[i].Virtual && !m.Virtual {
				methods[i] = m
			}
			return
		}
		seen[key] = len(methods)
		methods = append(methods, m)
	}
	if !static {
		if ts := idx.FindType(base); ts != nil && ts.Proxy != "" {
			first, _, _ := strings.Cut(ts.Proxy, "|")
			members, _, _ := idx.CollectMembers(first, "")
			for _, m := range members {
				add(idx.proxyMethod(ts, m.Name))
			}
		}
	}
	if class == RedisCache && !static {
		locks, _, _ := idx.CollectMembers(lockProvider, "")
		for _, m := range locks {
			add(m)
		}
	}
	for _, macro := range idx.macrosFor(base) {
		add(macro)
	}
	var names []string
	if static {
		target := idx.facadeTarget(base)
		if base == databaseFacade {
			names = append(slices.Clone(connectionCalls), "connection")
		}
		if idx.IsModel(base) {
			model = base
			target = idx.queryClass(model)
			names = modelCalls
		}
		if target != "" {
			forwarded, _, _ := idx.CollectMembers(target, "")
			for _, m := range forwarded {
				if m == nil || m.Kind == lsp.SymbolConstructor {
					continue
				}
				copy := *m
				copy.IsStatic = true
				add(&copy)
			}
		}
	} else {
		switch {
		case model != "" || idx.derivesFrom(base, builder):
			names = builderCalls
		case base == connection:
			names = connectionCalls
		case base == JoinClause:
			names = []string{"on", "orOn", "where", "orWhere"}
		case base == baseBuilder:
			names = queryCalls
		case base == collection || base == SupportCollection:
			names = collectionCalls
		case idx.IsModel(base):
			names = []string{"save", "toArray", "delete", "refresh", "newQuery", "getTable", "getConnection"}
			model = base
			names = append(names, builderCalls...)
			forwarded, _, _ := idx.CollectMembers(idx.queryClass(model), "")
			for _, m := range forwarded {
				if m.Kind != lsp.SymbolConstructor {
					add(m)
				}
			}
		}
	}
	if model != "" {
		members, _, _ := idx.CollectMembers(model, "")
		for _, m := range members {
			add(localScope(m, model, static))
		}
	}
	if model != "" || idx.derivesFrom(base, builder) {
		forwarded, _, _ := idx.CollectMembers(baseBuilder, "")
		for _, m := range forwarded {
			if m == nil || m.Kind == lsp.SymbolConstructor {
				continue
			}
			copy := *m
			copy.IsStatic = static
			add(&copy)
		}
	}
	for _, name := range names {
		if _, exists := seen[strings.ToLower(name)]; exists {
			continue
		}
		detail := name + "()"
		var result string
		if model != "" {
			result = modelResult(model, strings.ToLower(name))
		} else {
			result = idx.LaravelResult(class, name)
		}
		if result != "" {
			detail += ": " + result
		}
		add(&Symbol{Name: name, IsStatic: static, Virtual: true, Detail: detail})
	}
	return
}

// Laravel supplies these arguments when invoking the framework hooks.
// A matching method name alone does not establish a contract.
func (idx *Index) LaravelParameter(class, method string) string {
	switch {
	case strings.HasPrefix(method, "scope") && idx.IsModel(class):
		return ModelQuery(class)
	case method == "handle" && idx.derivesFrom(class, "Illuminate\\Auth\\Middleware\\Authenticate"):
		return "Illuminate\\Http\\Request"
	case method == "failed":
		for depth := 0; class != "" && depth < 64; depth++ {
			ts := idx.FindType(class)
			if ts == nil {
				break
			}
			if slices.Contains(ts.Interfaces, "Illuminate\\Contracts\\Queue\\ShouldQueue") {
				return "Throwable"
			}
			class = ts.Parent
		}
	}
	return ""
}
