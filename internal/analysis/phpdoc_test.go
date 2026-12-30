package analysis

import (
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func TestPHPDocTypeTargets(t *testing.T) {
	withPHP(t, `<?php
namespace Lib;
class Request {}
class JsonResponse {}
class ApiException {}
class Bag {}
namespace App;
use Lib\{Request as Input, JsonResponse, ApiException};
use Lib as L;
class Local {}
class Controller {
    /**
     * 中文说明
     * @param Input $request JsonResponse
     * @return ?JsonResponse | \Lib\Request[]
     * @throws ApiException 错误
     * @var L\Bag<int, Local[]> $items
     * @property-read Input&Local $sample
     * @param array{Input: Local, key:Input} $values
     * @return array
     * @see Input
     * @see \Lib\JsonResponse 中文说明 Input
     * @see https://example.org/Local
     * @see ./Input.php
     */
    function send() {}
    /*
     * @var JsonResponse $other
     */
    /** @var Input $v */
    private $v;
}
// @param Input $ignored
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, tc := range [][2]string{
			{"@see In", "Request"}, {"@see \\Lib\\JsonR", "JsonResponse"},
			{"@param In", "Request"}, {"@return ?JsonR", "JsonResponse"}, {"| \\Lib\\Re", "Request"}, {"@throws ApiException", "ApiException"},
			{"@var L\\Ba", "Bag"}, {"<int, Loc", "Local"}, {"Input&Lo", "Local"}, {"Input: Loc", "Local"}, {"key:In", "Request"}, {"@var In", "Request"}, {"@var JsonR", "JsonResponse"},
		} {
			p := pos(tc[0])
			def := Definition(v, idx, p)
			h := Hover(v, idx, p)
			if len(def) != 1 || def[0].Range.Start.Line != pos("class "+tc[1]).Line || h == nil || !strings.Contains(h.Contents.Value, tc[1]) {
				t.Errorf("%s: %+v", tc[0], def)
			}
		}
		for _, s := range []string{"@param Input $req", "$request JsonResp", "@return arr", "中文说明 In", "example.org/Loc", "./Inp", "// @param In", "array{Inp", "@var L\\Bag<int"} {
			if h := Hover(v, idx, pos(s)); h != nil {
				t.Errorf("not a class: %s", s)
			}
		}
	})
}

func TestPHPDocSeeMembers(t *testing.T) {
	withPHP(t, `<?php
class Connection {
    public const DRIVER = 'db';
    public $name;
    public function begin() {}
}
/**
 * @see Connection::begin() Connection
 * @see Connection::$name
 * @see Connection::DRIVER
 * @see Connection::unknown()
 */
class DB {}
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, pair := range [][2]string{
			{"@see Conn", "class Connection"}, {"::beg", "function begin"},
			{"::$na", "public $name"}, {"::DRI", "const DRIVER"},
		} {
			def := Definition(v, idx, pos(pair[0]))
			if len(def) != 1 || def[0].Range.Start.Line != pos(pair[1]).Line || Hover(v, idx, pos(pair[0])) == nil {
				t.Errorf("%s: %+v", pair[0], def)
			}
		}
		for _, marker := range []string{"::unk", "begin() Conn"} {
			if def := Definition(v, idx, pos(marker)); len(def) != 0 {
				t.Errorf("unexpected target for %s: %+v", marker, def)
			}
		}
	})
}
