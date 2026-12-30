package index

import (
	"strings"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/lsp"
)

type builtinFunc struct {
	name   string
	detail string
	doc    string
	since  config.PHPVersion
	params []ParamInfo
}

type builtinType struct {
	name  string
	kind  lsp.SymbolKind
	doc   string
	since config.PHPVersion
}

var coreBuiltinTypes = []builtinType{
	{name: "ReflectionClass", kind: lsp.SymbolClass, since: config.PHP80},
	{name: "ReflectionMethod", kind: lsp.SymbolClass, since: config.PHP80},
	{name: "ReflectionProperty", kind: lsp.SymbolClass, since: config.PHP80},
	{name: "SplQueue", kind: lsp.SymbolClass, since: config.PHP80},
	{name: "SplFileInfo", kind: lsp.SymbolClass, since: config.PHP80},
	{name: "DateTimeZone", kind: lsp.SymbolClass, since: config.PHP80},
	{name: "stdClass", kind: lsp.SymbolClass, doc: "Generic empty PHP class.", since: config.PHP80},
	{name: "Throwable", kind: lsp.SymbolInterface, doc: "Base interface for any object thrown via throw.", since: config.PHP80},
	{name: "Error", kind: lsp.SymbolClass, doc: "Base class for internal PHP errors.", since: config.PHP80},
	{name: "TypeError", kind: lsp.SymbolClass, doc: "Error thrown on argument or return type mismatch.", since: config.PHP80},
	{name: "ValueError", kind: lsp.SymbolClass, doc: "Error thrown when an argument has the right type but an invalid value.", since: config.PHP80},
	{name: "Exception", kind: lsp.SymbolClass, doc: "Base class for user exceptions.", since: config.PHP80},
	{name: "LogicException", kind: lsp.SymbolClass, doc: "Exception representing an error in program logic.", since: config.PHP80},
	{name: "RuntimeException", kind: lsp.SymbolClass, doc: "Exception thrown for runtime errors.", since: config.PHP80},
	{name: "InvalidArgumentException", kind: lsp.SymbolClass, doc: "Exception thrown when an argument is invalid.", since: config.PHP80},
	{name: "UnexpectedValueException", kind: lsp.SymbolClass, doc: "Exception thrown when a value does not match expected values.", since: config.PHP80},
	{name: "Closure", kind: lsp.SymbolClass, doc: "Class used to represent anonymous functions.", since: config.PHP80},
	{name: "Countable", kind: lsp.SymbolInterface, doc: "Classes implementing Countable can be used with count().", since: config.PHP80},
	{name: "Traversable", kind: lsp.SymbolInterface, since: config.PHP80},
	{name: "Iterator", kind: lsp.SymbolInterface, doc: "Interface for external iterators.", since: config.PHP80},
	{name: "IteratorAggregate", kind: lsp.SymbolInterface, doc: "Interface to create an external Iterator.", since: config.PHP80},
	{name: "ArrayAccess", kind: lsp.SymbolInterface, doc: "Interface to provide accessing objects as arrays.", since: config.PHP80},
	{name: "JsonSerializable", kind: lsp.SymbolInterface, doc: "Objects implementing JsonSerializable can customize json_encode().", since: config.PHP80},
	{name: "Stringable", kind: lsp.SymbolInterface, doc: "Denotes a class with a __toString() method.", since: config.PHP80},
	{name: "DateTimeInterface", kind: lsp.SymbolInterface, doc: "Common interface for DateTime and DateTimeImmutable.", since: config.PHP80},
	{name: "DateTime", kind: lsp.SymbolClass, doc: "Representation of date and time.", since: config.PHP80},
	{name: "DateTimeImmutable", kind: lsp.SymbolClass, doc: "Immutable representation of date and time.", since: config.PHP80},
	{name: "PDO", kind: lsp.SymbolClass, doc: "Represents a connection between PHP and a database server.", since: config.PHP80},
	{name: "UnitEnum", kind: lsp.SymbolInterface, doc: "Automatically implemented by all PHP enums (PHP 8.1+).", since: config.PHP81},
	{name: "BackedEnum", kind: lsp.SymbolInterface, doc: "Automatically implemented by backed PHP enums (PHP 8.1+).", since: config.PHP81},
	{name: "Fiber", kind: lsp.SymbolClass, doc: "Full-stack interruptible functions (PHP 8.1+).", since: config.PHP81},
	{name: "AllowDynamicProperties", kind: lsp.SymbolClass, doc: "Attribute allowing dynamic properties on a class (PHP 8.2+).", since: config.PHP82},
	{name: "SensitiveParameter", kind: lsp.SymbolClass, doc: "Attribute redacting a parameter value from stack traces (PHP 8.2+).", since: config.PHP82},
	{name: `Random\Randomizer`, kind: lsp.SymbolClass, doc: "Object-oriented API for random number generation (PHP 8.2+).", since: config.PHP82},
	{name: "Override", kind: lsp.SymbolClass, doc: "Attribute asserting that a method overrides a parent or interface method (PHP 8.3+).", since: config.PHP83},
}

var coreBuiltinFuncs = []builtinFunc{
	// Strings
	{name: "strlen", detail: "function strlen(string $string): int", doc: "Get string length.", since: config.PHP80, params: []ParamInfo{{Name: "string", Label: "string $string"}}},
	{name: "str_contains", detail: "function str_contains(string $haystack, string $needle): bool", doc: "Determine if a string contains a given substring.", since: config.PHP80, params: []ParamInfo{{Name: "haystack", Label: "string $haystack"}, {Name: "needle", Label: "string $needle"}}},
	{name: "str_starts_with", detail: "function str_starts_with(string $haystack, string $needle): bool", doc: "Checks if a string starts with a given substring.", since: config.PHP80, params: []ParamInfo{{Name: "haystack", Label: "string $haystack"}, {Name: "needle", Label: "string $needle"}}},
	{name: "str_ends_with", detail: "function str_ends_with(string $haystack, string $needle): bool", doc: "Checks if a string ends with a given substring.", since: config.PHP80, params: []ParamInfo{{Name: "haystack", Label: "string $haystack"}, {Name: "needle", Label: "string $needle"}}},
	{name: "trim", detail: "function trim(string $string, string $characters = \" \\n\\r\\t\\v\\x00\"): string", doc: "Strip whitespace from the beginning and end of a string.", since: config.PHP80, params: []ParamInfo{{Name: "string", Label: "string $string"}, {Name: "characters", Label: "string $characters"}}},
	{name: "ltrim", detail: "function ltrim(string $string, string $characters = \" \\n\\r\\t\\v\\x00\"): string", doc: "Strip whitespace from the beginning of a string.", since: config.PHP80, params: []ParamInfo{{Name: "string", Label: "string $string"}, {Name: "characters", Label: "string $characters"}}},
	{name: "rtrim", detail: "function rtrim(string $string, string $characters = \" \\n\\r\\t\\v\\x00\"): string", doc: "Strip whitespace from the end of a string.", since: config.PHP80, params: []ParamInfo{{Name: "string", Label: "string $string"}, {Name: "characters", Label: "string $characters"}}},
	{name: "strtolower", detail: "function strtolower(string $string): string", doc: "Make a string lowercase.", since: config.PHP80, params: []ParamInfo{{Name: "string", Label: "string $string"}}},
	{name: "strtoupper", detail: "function strtoupper(string $string): string", doc: "Make a string uppercase.", since: config.PHP80, params: []ParamInfo{{Name: "string", Label: "string $string"}}},
	{name: "substr", detail: "function substr(string $string, int $offset, ?int $length = null): string", doc: "Return part of a string.", since: config.PHP80, params: []ParamInfo{{Name: "string", Label: "string $string"}, {Name: "offset", Label: "int $offset"}, {Name: "length", Label: "?int $length = null"}}},
	{name: "str_replace", detail: "function str_replace(array|string $search, array|string $replace, string|array $subject, int &$count = null): string|array", doc: "Replace all occurrences of the search string with the replacement string.", since: config.PHP80, params: []ParamInfo{{Name: "search", Label: "array|string $search"}, {Name: "replace", Label: "array|string $replace"}, {Name: "subject", Label: "string|array $subject"}}},
	{name: "sprintf", detail: "function sprintf(string $format, mixed ...$values): string", doc: "Return a formatted string.", since: config.PHP80, params: []ParamInfo{{Name: "format", Label: "string $format"}, {Name: "values", Label: "mixed ...$values"}}},
	{name: "exp", detail: "function exp(float $num): float", doc: "Calculate e raised to a power.", since: config.PHP80, params: []ParamInfo{{Name: "num", Label: "float $num"}}},
	{name: "expm1", detail: "function expm1(float $num): float", doc: "Calculate exp(num) minus one accurately near zero.", since: config.PHP80, params: []ParamInfo{{Name: "num", Label: "float $num"}}},
	{name: "explode", detail: "function explode(string $separator, string $string, int $limit = PHP_INT_MAX): array", doc: "Split a string by a string.", since: config.PHP80, params: []ParamInfo{{Name: "separator", Label: "string $separator"}, {Name: "string", Label: "string $string"}, {Name: "limit", Label: "int $limit = PHP_INT_MAX"}}},
	{name: "implode", detail: "function implode(string $separator, array $array): string", doc: "Join array elements with a string.", since: config.PHP80, params: []ParamInfo{{Name: "separator", Label: "string $separator"}, {Name: "array", Label: "array $array"}}},
	{name: "preg_match", detail: "function preg_match(string $pattern, string $subject, array &$matches = null, int $flags = 0, int $offset = 0): int|false", doc: "Perform a regular expression match.", since: config.PHP80, params: []ParamInfo{{Name: "pattern", Label: "string $pattern"}, {Name: "subject", Label: "string $subject"}, {Name: "matches", Label: "array &$matches = null"}}},
	{name: "preg_replace", detail: "function preg_replace(string|array $pattern, string|array $replacement, string|array $subject, int $limit = -1, &$count = null): string|array|null", doc: "Perform a regular expression search and replace.", since: config.PHP80, params: []ParamInfo{{Name: "pattern", Label: "string|array $pattern"}, {Name: "replacement", Label: "string|array $replacement"}, {Name: "subject", Label: "string|array $subject"}, {Name: "limit", Label: "int $limit = -1"}, {Name: "count", Label: "&$count = null"}}},
	{name: "mb_strlen", detail: "function mb_strlen(string $string, ?string $encoding = null): int", doc: "Get string length (multibyte-safe).", since: config.PHP80, params: []ParamInfo{{Name: "string", Label: "string $string"}, {Name: "encoding", Label: "?string $encoding = null"}}},
	{name: "mb_substr", detail: "function mb_substr(string $string, int $start, ?int $length = null, ?string $encoding = null): string", doc: "Get part of string (multibyte-safe).", since: config.PHP80, params: []ParamInfo{{Name: "string", Label: "string $string"}, {Name: "start", Label: "int $start"}, {Name: "length", Label: "?int $length = null"}}},

	// Arrays
	{name: "count", detail: "function count(Countable|array $value, int $mode = COUNT_NORMAL): int", doc: "Counts all elements in an array or Countable object.", since: config.PHP80, params: []ParamInfo{{Name: "value", Label: "Countable|array $value"}, {Name: "mode", Label: "int $mode = COUNT_NORMAL"}}},
	{name: "in_array", detail: "function in_array(mixed $needle, array $haystack, bool $strict = false): bool", doc: "Checks if a value exists in an array.", since: config.PHP80, params: []ParamInfo{{Name: "needle", Label: "mixed $needle"}, {Name: "haystack", Label: "array $haystack"}, {Name: "strict", Label: "bool $strict = false"}}},
	{name: "array_map", detail: "function array_map(?callable $callback, array $array, array ...$arrays): array", doc: "Applies the callback to the elements of the given arrays.", since: config.PHP80, params: []ParamInfo{{Name: "callback", Label: "?callable $callback"}, {Name: "array", Label: "array $array"}, {Name: "arrays", Label: "array ...$arrays"}}},
	{name: "array_filter", detail: "function array_filter(array $array, ?callable $callback = null, int $mode = 0): array", doc: "Filters elements of an array using a callback function.", since: config.PHP80, params: []ParamInfo{{Name: "array", Label: "array $array"}, {Name: "callback", Label: "?callable $callback = null"}, {Name: "mode", Label: "int $mode = 0"}}},
	{name: "array_reduce", detail: "function array_reduce(array $array, callable $callback, mixed $initial = null): mixed", doc: "Iteratively reduce the array to a single value using a callback.", since: config.PHP80, params: []ParamInfo{{Name: "array", Label: "array $array"}, {Name: "callback", Label: "callable $callback"}, {Name: "initial", Label: "mixed $initial = null"}}},
	{name: "array_merge", detail: "function array_merge(array ...$arrays): array", doc: "Merge one or more arrays.", since: config.PHP80, params: []ParamInfo{{Name: "arrays", Label: "array ...$arrays"}}},
	{name: "array_keys", detail: "function array_keys(array $array): array", doc: "Return all the keys or a subset of the keys of an array.", since: config.PHP80, params: []ParamInfo{{Name: "array", Label: "array $array"}}},
	{name: "array_values", detail: "function array_values(array $array): array", doc: "Return all the values of an array.", since: config.PHP80, params: []ParamInfo{{Name: "array", Label: "array $array"}}},
	{name: "array_key_exists", detail: "function array_key_exists(int|string $key, array $array): bool", doc: "Checks if the given key or index exists in the array.", since: config.PHP80, params: []ParamInfo{{Name: "key", Label: "int|string $key"}, {Name: "array", Label: "array $array"}}},
	{name: "array_search", detail: "function array_search(mixed $needle, array $haystack, bool $strict = false): int|string|false", doc: "Searches the array for a given value and returns the first key.", since: config.PHP80, params: []ParamInfo{{Name: "needle", Label: "mixed $needle"}, {Name: "haystack", Label: "array $haystack"}, {Name: "strict", Label: "bool $strict = false"}}},
	{name: "array_slice", detail: "function array_slice(array $array, int $offset, ?int $length = null, bool $preserve_keys = false): array", doc: "Extract a slice of the array.", since: config.PHP80, params: []ParamInfo{{Name: "array", Label: "array $array"}, {Name: "offset", Label: "int $offset"}, {Name: "length", Label: "?int $length = null"}}},
	{name: "array_unique", detail: "function array_unique(array $array, int $flags = SORT_STRING): array", doc: "Removes duplicate values from an array.", since: config.PHP80, params: []ParamInfo{{Name: "array", Label: "array $array"}, {Name: "flags", Label: "int $flags = SORT_STRING"}}},
	{name: "array_column", detail: "function array_column(array $array, int|string|null $column_key, int|string|null $index_key = null): array", doc: "Return the values from a single column in the input array.", since: config.PHP80, params: []ParamInfo{{Name: "array", Label: "array $array"}, {Name: "column_key", Label: "int|string|null $column_key"}, {Name: "index_key", Label: "int|string|null $index_key = null"}}},
	{name: "array_combine", detail: "function array_combine(array $keys, array $values): array", doc: "Creates an array by using one array for keys and another for its values.", since: config.PHP80, params: []ParamInfo{{Name: "keys", Label: "array $keys"}, {Name: "values", Label: "array $values"}}},
	{name: "array_diff", detail: "function array_diff(array $array, array ...$excludes): array", doc: "Computes the difference of arrays.", since: config.PHP80, params: []ParamInfo{{Name: "array", Label: "array $array"}, {Name: "excludes", Label: "array ...$excludes"}}},
	{name: "array_intersect", detail: "function array_intersect(array $array, array ...$arrays): array", doc: "Computes the intersection of arrays.", since: config.PHP80, params: []ParamInfo{{Name: "array", Label: "array $array"}, {Name: "arrays", Label: "array ...$arrays"}}},
	{name: "array_chunk", detail: "function array_chunk(array $array, int $length, bool $preserve_keys = false): array", doc: "Split an array into chunks.", since: config.PHP80, params: []ParamInfo{{Name: "array", Label: "array $array"}, {Name: "length", Label: "int $length"}}},
	{name: "array_is_list", detail: "function array_is_list(array $array): bool", doc: "Checks whether a given array is a list (PHP 8.1+).", since: config.PHP81, params: []ParamInfo{{Name: "array", Label: "array $array"}}},
	{name: "range", detail: "function range(string|int|float $start, string|int|float $end, int|float $step = 1): array", doc: "Create an array containing a range of elements.", since: config.PHP80, params: []ParamInfo{{Name: "start", Label: "string|int|float $start"}, {Name: "end", Label: "string|int|float $end"}, {Name: "step", Label: "int|float $step = 1"}}},
	{name: "sort", detail: "function sort(array &$array, int $flags = SORT_REGULAR): true", doc: "Sort an array in ascending order.", since: config.PHP80, params: []ParamInfo{{Name: "array", Label: "array &$array"}, {Name: "flags", Label: "int $flags = SORT_REGULAR"}}},
	{name: "usort", detail: "function usort(array &$array, callable $callback): true", doc: "Sort an array by values using a user-defined comparison function.", since: config.PHP80, params: []ParamInfo{{Name: "array", Label: "array &$array"}, {Name: "callback", Label: "callable $callback"}}},

	// JSON & URL & Filesystem
	{name: "json_encode", detail: "function json_encode(mixed $value, int $flags = 0, int $depth = 512): string|false", doc: "Returns the JSON representation of a value.", since: config.PHP80, params: []ParamInfo{{Name: "value", Label: "mixed $value"}, {Name: "flags", Label: "int $flags = 0"}, {Name: "depth", Label: "int $depth = 512"}}},
	{name: "json_decode", detail: "function json_decode(string $json, ?bool $associative = null, int $depth = 512, int $flags = 0): mixed", doc: "Decodes a JSON string.", since: config.PHP80, params: []ParamInfo{{Name: "json", Label: "string $json"}, {Name: "associative", Label: "?bool $associative = null"}, {Name: "depth", Label: "int $depth = 512"}, {Name: "flags", Label: "int $flags = 0"}}},
	{name: "json_validate", detail: "function json_validate(string $json, int $depth = 512, int $flags = 0): bool", doc: "Validate a string contains valid JSON (PHP 8.3+).", since: config.PHP83, params: []ParamInfo{{Name: "json", Label: "string $json"}, {Name: "depth", Label: "int $depth = 512"}, {Name: "flags", Label: "int $flags = 0"}}},
	{name: "dirname", detail: "function dirname(string $path, int $levels = 1): string", doc: "Returns a parent directory's path.", since: config.PHP80, params: []ParamInfo{{Name: "path", Label: "string $path"}, {Name: "levels", Label: "int $levels = 1"}}},
	{name: "basename", detail: "function basename(string $path, string $suffix = \"\"): string", doc: "Returns trailing name component of path.", since: config.PHP80, params: []ParamInfo{{Name: "path", Label: "string $path"}, {Name: "suffix", Label: "string $suffix = \"\""}}},
	{name: "realpath", detail: "function realpath(string $path): string|false", doc: "Returns canonicalized absolute pathname.", since: config.PHP80, params: []ParamInfo{{Name: "path", Label: "string $path"}}},
	{name: "file_exists", detail: "function file_exists(string $filename): bool", doc: "Checks whether a file or directory exists.", since: config.PHP80, params: []ParamInfo{{Name: "filename", Label: "string $filename"}}},
	{name: "file_get_contents", detail: "function file_get_contents(string $filename, bool $use_include_path = false): string|false", doc: "Reads entire file into a string.", since: config.PHP80, params: []ParamInfo{{Name: "filename", Label: "string $filename"}}},
	{name: "file_put_contents", detail: "function file_put_contents(string $filename, mixed $data, int $flags = 0): int|false", doc: "Write data to a file.", since: config.PHP80, params: []ParamInfo{{Name: "filename", Label: "string $filename"}, {Name: "data", Label: "mixed $data"}, {Name: "flags", Label: "int $flags = 0"}}},
	{name: "getenv", detail: "function getenv(?string $name = null, bool $local_only = false): string|array|false", doc: "Gets the value of a single or all environment variables.", since: config.PHP80, params: []ParamInfo{{Name: "name", Label: "?string $name = null"}, {Name: "local_only", Label: "bool $local_only = false"}}},
	{name: "http_build_query", detail: "function http_build_query(array|object $data, string $numeric_prefix = \"\"): string", doc: "Generate URL-encoded query string.", since: config.PHP80, params: []ParamInfo{{Name: "data", Label: "array|object $data"}, {Name: "numeric_prefix", Label: "string $numeric_prefix = \"\""}}},
	{name: "parse_url", detail: "function parse_url(string $url, int $component = -1): int|string|array|null|false", doc: "Parse a URL and return its components.", since: config.PHP80, params: []ParamInfo{{Name: "url", Label: "string $url"}, {Name: "component", Label: "int $component = -1"}}},

	// Types, Reflection & Misc
	{name: "is_array", detail: "function is_array(mixed $value): bool", doc: "Finds whether a variable is an array.", since: config.PHP80, params: []ParamInfo{{Name: "value", Label: "mixed $value"}}},
	{name: "is_string", detail: "function is_string(mixed $value): bool", doc: "Find whether the type of a variable is string.", since: config.PHP80, params: []ParamInfo{{Name: "value", Label: "mixed $value"}}},
	{name: "is_int", detail: "function is_int(mixed $value): bool", doc: "Find whether the type of a variable is integer.", since: config.PHP80, params: []ParamInfo{{Name: "value", Label: "mixed $value"}}},
	{name: "is_bool", detail: "function is_bool(mixed $value): bool", doc: "Finds out whether a variable is a boolean.", since: config.PHP80, params: []ParamInfo{{Name: "value", Label: "mixed $value"}}},
	{name: "is_null", detail: "function is_null(mixed $value): bool", doc: "Finds whether a variable is null.", since: config.PHP80, params: []ParamInfo{{Name: "value", Label: "mixed $value"}}},
	{name: "is_object", detail: "function is_object(mixed $value): bool", doc: "Finds whether a variable is an object.", since: config.PHP80, params: []ParamInfo{{Name: "value", Label: "mixed $value"}}},
	{name: "is_callable", detail: "function is_callable(mixed $value, bool $syntax_only = false): bool", doc: "Verify that a value can be called as a function.", since: config.PHP80, params: []ParamInfo{{Name: "value", Label: "mixed $value"}, {Name: "syntax_only", Label: "bool $syntax_only = false"}}},
	{name: "class_exists", detail: "function class_exists(string $class, bool $autoload = true): bool", doc: "Checks if the class has been defined.", since: config.PHP80, params: []ParamInfo{{Name: "class", Label: "string $class"}, {Name: "autoload", Label: "bool $autoload = true"}}},
	{name: "interface_exists", detail: "function interface_exists(string $interface, bool $autoload = true): bool", doc: "Checks if the interface has been defined.", since: config.PHP80, params: []ParamInfo{{Name: "interface", Label: "string $interface"}, {Name: "autoload", Label: "bool $autoload = true"}}},
	{name: "enum_exists", detail: "function enum_exists(string $enum, bool $autoload = true): bool", doc: "Checks if the enum has been defined (PHP 8.1+).", since: config.PHP81, params: []ParamInfo{{Name: "enum", Label: "string $enum"}, {Name: "autoload", Label: "bool $autoload = true"}}},
	{name: "method_exists", detail: "function method_exists(object|string $object_or_class, string $method): bool", doc: "Checks if the class method exists.", since: config.PHP80, params: []ParamInfo{{Name: "object_or_class", Label: "object|string $object_or_class"}, {Name: "method", Label: "string $method"}}},
	{name: "function_exists", detail: "function function_exists(string $function): bool", doc: "Return true if the given function has been defined.", since: config.PHP80, params: []ParamInfo{{Name: "function", Label: "string $function"}}},
	{name: "property_exists", detail: "function property_exists(object|string $object_or_class, string $property): bool", doc: "Checks if the object or class has a property.", since: config.PHP80, params: []ParamInfo{{Name: "object_or_class", Label: "object|string $object_or_class"}, {Name: "property", Label: "string $property"}}},
	{name: "get_class", detail: "function get_class(object $object): string", doc: "Returns the name of the class of an object.", since: config.PHP80, params: []ParamInfo{{Name: "object", Label: "object $object"}}},
	{name: "var_dump", detail: "function var_dump(mixed $value, mixed ...$values): void", doc: "Dumps information about a variable.", since: config.PHP80, params: []ParamInfo{{Name: "value", Label: "mixed $value"}, {Name: "values", Label: "mixed ...$values"}}},
	{name: "print_r", detail: "function print_r(mixed $value, bool $return = false): string|bool", doc: "Prints human-readable information about a variable.", since: config.PHP80, params: []ParamInfo{{Name: "value", Label: "mixed $value"}, {Name: "return", Label: "bool $return = false"}}},
	{name: "date", detail: "function date(string $format, ?int $timestamp = null): string", doc: "Format a Unix timestamp.", since: config.PHP80, params: []ParamInfo{{Name: "format", Label: "string $format"}, {Name: "timestamp", Label: "?int $timestamp = null"}}},
	{name: "time", detail: "function time(): int", doc: "Return current Unix timestamp.", since: config.PHP80},
	{name: "strtotime", detail: "function strtotime(string $datetime, ?int $baseTimestamp = null): int|false", doc: "Parse about any English textual datetime description into a Unix timestamp.", since: config.PHP80, params: []ParamInfo{{Name: "datetime", Label: "string $datetime"}, {Name: "baseTimestamp", Label: "?int $baseTimestamp = null"}}},
	{name: "md5", detail: "function md5(string $string, bool $binary = false): string", doc: "Calculate the md5 hash of a string.", since: config.PHP80, params: []ParamInfo{{Name: "string", Label: "string $string"}, {Name: "binary", Label: "bool $binary = false"}}},
	{name: "sha1", detail: "function sha1(string $string, bool $binary = false): string", doc: "Calculate the sha1 hash of a string.", since: config.PHP80, params: []ParamInfo{{Name: "string", Label: "string $string"}, {Name: "binary", Label: "bool $binary = false"}}},
	{name: "hash", detail: "function hash(string $algo, string $data, bool $binary = false, array $options = []): string", doc: "Generate a hash value (message digest).", since: config.PHP80, params: []ParamInfo{{Name: "algo", Label: "string $algo"}, {Name: "data", Label: "string $data"}, {Name: "binary", Label: "bool $binary = false"}}},
	{name: "max", detail: "function max(mixed $value, mixed ...$values): mixed", doc: "Find highest value.", since: config.PHP80, params: []ParamInfo{{Name: "value", Label: "mixed $value"}, {Name: "values", Label: "mixed ...$values"}}},
	{name: "min", detail: "function min(mixed $value, mixed ...$values): mixed", doc: "Find lowest value.", since: config.PHP80, params: []ParamInfo{{Name: "value", Label: "mixed $value"}, {Name: "values", Label: "mixed ...$values"}}},
	{name: "abs", detail: "function abs(int|float $num): int|float", doc: "Absolute value.", since: config.PHP80, params: []ParamInfo{{Name: "num", Label: "int|float $num"}}},
	{name: "round", detail: "function round(int|float $num, int $precision = 0): float", doc: "Rounds a float.", since: config.PHP80, params: []ParamInfo{{Name: "num", Label: "int|float $num"}, {Name: "precision", Label: "int $precision = 0"}}},
	{name: "floor", detail: "function floor(int|float $num): float", doc: "Round fractions down.", since: config.PHP80, params: []ParamInfo{{Name: "num", Label: "int|float $num"}}},
	{name: "ceil", detail: "function ceil(int|float $num): float", doc: "Round fractions up.", since: config.PHP80, params: []ParamInfo{{Name: "num", Label: "int|float $num"}}},
}

func (idx *Index) registerBuiltins(target config.PHPVersion) {
	for _, bt := range coreBuiltinTypes {
		if target.LessThan(bt.since) {
			continue
		}
		key := strings.ToLower(bt.name)
		idx.typesByFQN[key] = &TypeSymbol{
			Symbol: Symbol{
				Name:      bt.name,
				FQN:       bt.name,
				Kind:      bt.kind,
				Detail:    bt.name,
				Doc:       bt.doc,
				IsBuiltin: true,
			},
			Methods:    make(map[string]*Symbol),
			Properties: make(map[string]*Symbol),
			Constants:  make(map[string]*Symbol),
		}
	}
	if target.LessThan(config.PHP80) {
		return
	}
	idx.registerCoreMethods()
	// Core PHP classes have signatures but no PHP declaration to jump to.
	for child, parent := range map[string]string{
		"typeerror": "Error", "valueerror": "Error",
		"logicexception": "Exception", "runtimeexception": "Exception", "invalidargumentexception": "LogicException", "unexpectedvalueexception": "RuntimeException",
	} {
		idx.typesByFQN[child].Parent = parent
	}
	for _, name := range []string{"exception", "error"} {
		idx.typesByFQN[name].Interfaces = []string{"Throwable"}
	}
	for _, name := range []string{"datetime", "datetimeimmutable"} {
		idx.typesByFQN[name].Interfaces = []string{"DateTimeInterface"}
	}
	date := idx.typesByFQN["datetimeinterface"]
	date.Methods["format"] = &Symbol{Name: "format", FQN: "DateTimeInterface::format", Container: date.FQN, Detail: "public function format(string $format): string", Params: []ParamInfo{{Name: "format", Label: "string $format"}}, Kind: lsp.SymbolMethod, IsBuiltin: true, Visibility: "public"}
	date.Methods["gettimestamp"] = &Symbol{Name: "getTimestamp", FQN: "DateTimeInterface::getTimestamp", Container: date.FQN, Detail: "public function getTimestamp(): int", Kind: lsp.SymbolMethod, IsBuiltin: true, Visibility: "public"}
	for name, typ := range map[string]string{"date_create": "DateTime", "date_create_immutable": "DateTimeImmutable"} {
		idx.funcsByFQN[name] = &Symbol{Name: name, FQN: name, Kind: lsp.SymbolFunction, Detail: "function " + name + "(string $datetime = 'now', ?DateTimeZone $timezone = null): " + typ + "|false", Params: []ParamInfo{{Name: "datetime", Label: "string $datetime = 'now'"}, {Name: "timezone", Label: "?DateTimeZone $timezone = null"}}, IsBuiltin: true, ObjectType: typ}
	}
	throwable := idx.typesByFQN["throwable"]
	for name, result := range map[string]string{"getMessage": "string", "getCode": "int", "getFile": "string", "getLine": "int", "getTrace": "array", "getTraceAsString": "string", "getPrevious": "?Throwable"} {
		m := &Symbol{Name: name, FQN: "Throwable::" + name, Container: "Throwable", Detail: "public function " + name + "(): " + result, Kind: lsp.SymbolMethod, IsBuiltin: true, Visibility: "public"}
		if name == "getPrevious" {
			m.ObjectType = "Throwable"
		}
		throwable.Methods[strings.ToLower(name)] = m
	}
	// The concrete internal classes already implement their interfaces.
	// Keep their methods separate so the owning class and final flag survive.
	for _, name := range []string{"exception", "error", "datetime", "datetimeimmutable"} {
		cls := idx.typesByFQN[name]
		iface := idx.typesByFQN[strings.ToLower(cls.Interfaces[0])]
		for key, method := range iface.Methods {
			impl := *method
			impl.Container = cls.FQN
			impl.FQN = cls.FQN + "::" + impl.Name
			impl.IsFinal = iface == throwable
			impl.Params = append([]ParamInfo(nil), method.Params...)
			cls.Methods[key] = &impl
		}
	}
	for _, bf := range coreBuiltinFuncs {
		if target.LessThan(bf.since) {
			continue
		}
		key := strings.ToLower(bf.name)
		idx.funcsByFQN[key] = &Symbol{
			Name:      bf.name,
			FQN:       bf.name,
			Kind:      lsp.SymbolFunction,
			Detail:    bf.detail,
			Doc:       bf.doc,
			Params:    append([]ParamInfo(nil), bf.params...),
			IsBuiltin: true,
		}
	}
	// Builtin stubs have labels instead of syntax nodes. Populate the same
	// declaration metadata without modifying the shared signature tables.
	for _, fn := range idx.funcsByFQN {
		builtinSignature(fn)
	}
	for _, ts := range idx.typesByFQN {
		for _, m := range ts.Methods {
			builtinSignature(m)
		}
	}
}

func builtinSignature(sym *Symbol) {
	if !sym.IsBuiltin {
		return
	}
	if _, ret, ok := strings.Cut(sym.Detail, "): "); ok {
		sym.NativeType = builtinNative(ret)
	}
	for i := range sym.Params {
		p := &sym.Params[i]
		head, _, ok := strings.Cut(p.Label, "$")
		if !ok {
			continue
		}
		p.Optional = strings.Contains(p.Label, "=")
		p.ByReference = strings.Contains(head, "&")
		p.Variadic = strings.Contains(head, "...")
		p.NativeType = builtinNative(strings.TrimRight(head, " .&"))
	}
}

func builtinNative(raw string) string {
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "?") {
		raw = raw[1:] + "|null"
	}
	parts := strings.Split(raw, "|")
	for i, part := range parts {
		if len(part) > 0 && part[0] >= 'A' && part[0] <= 'Z' {
			parts[i] = "\\" + part
		}
	}
	return strings.Join(parts, "|")
}

// Core methods have no file location. Keep the displayed signature separate
// from the type used to follow a call chain.
func (idx *Index) registerCoreMethods() {
	add := func(class, name, ret, obj string, params ...string) {
		ts := idx.typesByFQN[strings.ToLower(class)]
		m := &Symbol{Name: name, FQN: class + "::" + name, Container: class, Visibility: "public", IsBuiltin: true, Kind: lsp.SymbolMethod, ObjectType: obj, IsAbstract: ts.Kind == lsp.SymbolInterface}
		m.Detail = "public function " + name + "(" + strings.Join(params, ", ") + ")"
		if name == "__construct" {
			m.Kind = lsp.SymbolConstructor
		} else {
			m.Detail += ": " + ret
		}
		for _, label := range params {
			_, part, _ := strings.Cut(label, "$")
			key, _, _ := strings.Cut(part, " ")
			m.Params = append(m.Params, ParamInfo{Name: key, Label: label})
		}
		ts.Methods[strings.ToLower(name)] = m
	}
	// Some internal interfaces have tentative return types in PHP 8.
	add("Countable", "count", "int", "")
	add("JsonSerializable", "jsonSerialize", "mixed", "")
	add("Stringable", "__toString", "string", "")
	add("IteratorAggregate", "getIterator", "Traversable", "")
	add("Iterator", "current", "mixed", "")
	add("Iterator", "key", "mixed", "")
	add("Iterator", "next", "void", "")
	add("Iterator", "rewind", "void", "")
	add("Iterator", "valid", "bool", "")
	add("ArrayAccess", "offsetExists", "bool", "", "mixed $offset")
	add("ArrayAccess", "offsetGet", "mixed", "", "mixed $offset")
	add("ArrayAccess", "offsetSet", "void", "", "mixed $offset", "mixed $value")
	add("ArrayAccess", "offsetUnset", "void", "", "mixed $offset")
	for _, class := range []string{"Exception", "Error"} {
		add(class, "__toString", "string", "")
		add(class, "__construct", "", "", "string $message = ''", "int $code = 0", "?Throwable $previous = null")
	}
	for _, class := range []string{"DateTime", "DateTimeImmutable"} {
		add(class, "setTimezone", class, "static", "DateTimeZone $timezone")
		add(class, "modify", class+"|false", "static", "string $modifier")
		add(class, "setTime", class, "static", "int $hour", "int $minute", "int $second = 0", "int $microsecond = 0")
	}
	add("ReflectionClass", "getConstants", "array", "", "?int $filter = null")
	add("ReflectionClass", "getProperties", "array", "array<ReflectionProperty>", "?int $filter = null")
	add("ReflectionClass", "getProperty", "ReflectionProperty", "ReflectionProperty", "string $name")
	add("ReflectionClass", "getMethod", "ReflectionMethod", "ReflectionMethod", "string $name")
	for _, class := range []string{"ReflectionMethod", "ReflectionProperty"} {
		add(class, "isStatic", "bool", "")
		add(class, "setAccessible", "void", "", "bool $accessible")
		add(class, "getName", "string", "")
	}
	add("ReflectionProperty", "getValue", "mixed", "", "?object $object = null")
	add("SplQueue", "enqueue", "void", "", "mixed $value")
	add("SplQueue", "bottom", "mixed", "")
	add("SplFileInfo", "getFilename", "string", "")
}
