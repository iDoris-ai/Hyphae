package intent2

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/iDoris-ai/hyphae/internal/social"
)

var (
	pkA = strings.Repeat("a", 64) // intent author
	pkB = strings.Repeat("b", 64) // responder
	pkC = strings.Repeat("c", 64) // outsider
)

const t0 = int64(1_700_000_000)

var intentID = id(1)

func id(n int) string { return fmt.Sprintf("%064x", n) }

func env(n int, author string, at int64, content string) social.Envelope {
	return social.Envelope{ID: id(n), Author: author, CreatedAt: at, Content: json.RawMessage(content)}
}

// intentBody builds a v2 intent body with fields overridden by kv (raw JSON
// "key":value pairs replacing the defaults of the same key; "" deletes).
func intentBody(over map[string]string) string {
	f := map[string]string{
		"category": `"meal"`, "pv": `1`, "summary": `"hotpot tonight"`,
		"expires_at": fmt.Sprint(t0 + 3600), "via": `"agent"`,
	}
	for k, v := range over {
		if v == "" {
			delete(f, k)
		} else {
			f[k] = v
		}
	}
	parts := []string{`"v":2`, `"type":"intent"`}
	for k, v := range f {
		parts = append(parts, fmt.Sprintf("%q:%s", k, v))
	}
	return "{" + strings.Join(parts, ",") + "}"
}

func q(s string) string { b, _ := json.Marshal(s); return string(b) }

func ref(typ, extra string) string {
	return fmt.Sprintf(`{"v":2,"type":%q,"intent":%q%s}`, typ, intentID, extra)
}

func TestParseIntent(t *testing.T) {
	good := map[string]map[string]string{
		"defaults":          nil,
		"category charset":  {"category": `"night-out-2"`},
		"category 32":       {"category": q(strings.Repeat("a", 32))},
		"pv max":            {"pv": `1000`},
		"role":              {"role": `"sell"`},
		"role 16 with _":    {"role": q("a" + strings.Repeat("_", 15))},
		"summary 280 runes": {"summary": q(strings.Repeat("火", 280))},
		"window":            {"window": `{"from":1,"to":2}`},
		"area 64 runes":     {"area": q(strings.Repeat("区", 64))},
		"geo 6":             {"geo": `"wtw3e9"`},
		"party min=max=1":   {"party": `{"min":1,"max":1}`},
		"party max 20":      {"party": `{"min":1,"max":20}`},
		"offer values":      {"offer": `{"price":450000,"nego":true,"cur":"cny","method":["meet"],"budget":[0,15000]}`},
		"offer 16 entries": {"offer": `{"` + strings.Join([]string{
			"k01", "k02", "k03", "k04", "k05", "k06", "k07", "k08",
			"k09", "k10", "k11", "k12", "k13", "k14", "k15", "k16",
		}, `":1,"`) + `":1}`},
		"need all ops":     {"need": `[["method","has","meet"],["price","<=",350000],["price",">=",1],["k","=","v"],["k","!=","v"],["age","in",[1,2]],["free","overlap",[1,2]]]`},
		"need 16":          {"need": `[` + strings.TrimSuffix(strings.Repeat(`["k","=",1],`, 16), ",") + `]`},
		"via human":        {"via": `"human"`},
		"expires 30 days":  {"expires_at": fmt.Sprint(t0 + MaxLifetime)},
		"expires next sec": {"expires_at": fmt.Sprint(t0 + 1)},
	}
	for name, over := range good {
		m, err := Parse(env(1, pkA, t0, intentBody(over)))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if b, ok := m.Body.(*Intent); !ok || m.Type != "intent" || m.Ref != "" || b.Category == "" {
			t.Errorf("%s: got %+v", name, m)
		}
	}
	bad := map[string]map[string]string{
		"category empty":      {"category": `""`},
		"category 33":         {"category": q(strings.Repeat("a", 33))},
		"category uppercase":  {"category": `"Meal"`},
		"category underscore": {"category": `"a_b"`},
		"category missing":    {"category": ""},
		"pv 0":                {"pv": `0`},
		"pv negative":         {"pv": `-1`},
		"pv missing":          {"pv": ""},
		"pv float":            {"pv": `1.5`},
		"pv 1001":             {"pv": `1001`},
		"window too far":      {"window": fmt.Sprintf(`{"from":1,"to":%d}`, t0+2*MaxLifetime+1)},
		"need empty":          {"need": `[]`},
		"need in scalar":      {"need": `[["price","in",100]]`},
		"need has list":       {"need": `[["method","has",["meet"]]]`},
		"need <= list":        {"need": `[["price","<=",[1,2]]]`},
		"role empty":          {"role": `""`},
		"role 17":             {"role": q(strings.Repeat("a", 17))},
		"role digit":          {"role": `"a1"`},
		"role dash":           {"role": `"a-b"`},
		"summary empty":       {"summary": `""`},
		"summary blank":       {"summary": `"   "`},
		"summary 281 runes":   {"summary": q(strings.Repeat("火", 281))},
		"summary missing":     {"summary": ""},
		"window from 0":       {"window": `{"from":0,"to":5}`},
		"window from=to":      {"window": `{"from":5,"to":5}`},
		"window from>to":      {"window": `{"from":6,"to":5}`},
		"window extra field":  {"window": `{"from":1,"to":2,"tz":"x"}`},
		"area empty":          {"area": `""`},
		"area 65 runes":       {"area": q(strings.Repeat("区", 65))},
		"geo empty":           {"geo": `""`},
		"geo 7":               {"geo": `"wtw3e9x"`},
		"geo invalid char a":  {"geo": `"wtw3a"`},
		"geo invalid char i":  {"geo": `"wtw3i"`},
		"party min 0":         {"party": `{"min":0,"max":2}`},
		"party min>max":       {"party": `{"min":3,"max":2}`},
		"party max 21":        {"party": `{"min":1,"max":21}`},
		"expires at event":    {"expires_at": fmt.Sprint(t0)},
		"expires before":      {"expires_at": fmt.Sprint(t0 - 1)},
		"expires 30d + 1":     {"expires_at": fmt.Sprint(t0 + MaxLifetime + 1)},
		"expires missing":     {"expires_at": ""},
		"offer empty":         {"offer": `{}`},
		"offer 17 entries":    {"offer": `{"` + strings.Join([]string{"k01", "k02", "k03", "k04", "k05", "k06", "k07", "k08", "k09", "k10", "k11", "k12", "k13", "k14", "k15", "k16", "k17"}, `":1,"`) + `":1}`},
		"offer bad key":       {"offer": `{"Bad":1}`},
		"offer float value":   {"offer": `{"price":1.5}`},
		"offer exponent":      {"offer": `{"price":1e3}`},
		"offer null value":    {"offer": `{"price":null}`},
		"offer empty list":    {"offer": `{"k":[]}`},
		"offer mixed list":    {"offer": `{"k":["a",1]}`},
		"offer 17-item list":  {"offer": `{"k":[` + strings.TrimSuffix(strings.Repeat(`1,`, 17), ",") + `]}`},
		"offer text 513":      {"offer": `{"k":` + q(strings.Repeat("值", 513)) + `}`},
		"offer nested obj":    {"offer": `{"k":{"x":1}}`},
		"need 17":             {"need": `[` + strings.TrimSuffix(strings.Repeat(`["k","=",1],`, 17), ",") + `]`},
		"need pair":           {"need": `[["k","="]]`},
		"need 4 items":        {"need": `[["k","=",1,"x"]]`},
		"need bad op":         {"need": `[["k","~",1]]`},
		"need bad key":        {"need": `[["Bad","=",1]]`},
		"need number key":     {"need": `[[1,"=",1]]`},
		"need null value":     {"need": `[["k","=",null]]`},
		"need not array":      {"need": `[{"k":"method"}]`},
		"via missing":         {"via": ""},
		"via bot":             {"via": `"bot"`},
		"unknown field":       {"goal": `"sell it"`},
	}
	for name, over := range bad {
		if _, err := Parse(env(1, pkA, t0, intentBody(over))); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestParseIntentCanonicalValues(t *testing.T) {
	// 2^53+1 is not representable as float64; UseNumber must keep it exact.
	m, err := Parse(env(1, pkA, t0, intentBody(map[string]string{
		"offer": `{"big":9007199254740993,"s":"x","b":true,"l":["a","b"],"r":[1,2]}`,
		"need":  `[["price","<=",9007199254740993]]`,
	})))
	if err != nil {
		t.Fatal(err)
	}
	b := m.Body.(*Intent)
	if got := b.Offer["big"]; got != int64(9007199254740993) {
		t.Errorf("big = %v (%T), want int64(9007199254740993)", got, got)
	}
	if got := b.Offer["l"]; !EqualValue(got, []string{"a", "b"}) {
		t.Errorf("l = %v (%T)", got, got)
	}
	if got := b.Offer["r"]; !EqualValue(got, []int64{1, 2}) {
		t.Errorf("r = %v (%T)", got, got)
	}
	if b.Offer["b"] != true || b.Offer["s"] != "x" {
		t.Errorf("scalar values wrong: %v", b.Offer)
	}
	if len(b.Need) != 1 || b.Need[0].Key != "price" || b.Need[0].Op != "<=" || b.Need[0].Val != int64(9007199254740993) {
		t.Errorf("need = %+v", b.Need)
	}
}

func TestParseReplies(t *testing.T) {
	good := map[string]string{
		"respond":               ref("respond", `,"fields":{"diet":["no_spicy"],"free":[1,2]},"via":"agent"`),
		"respond ask":           ref("respond", `,"fields":{"k":"v"},"ask":["a","b"],"via":"human"`),
		"respond ask 8":         ref("respond", `,"fields":{"k":"v"},"ask":["a1","a2","a3","a4","a5","a6","a7","a8"],"via":"agent"`),
		"respond 16 fields":     ref("respond", `,"fields":`+bigFields(16)+`,"via":"agent"`),
		"disclose round 1":      ref("disclose", `,"round":1,"fields":{"k":"v"}`),
		"disclose round 4":      ref("disclose", `,"round":4,"fields":{"k":"v"},"ask":["k2"]`),
		"propose terms":         ref("propose", `,"terms":{"price":420000,"cur":"cny"}`),
		"propose 16 terms":      ref("propose", `,"terms":`+bigFields(16)),
		"propose valid_until":   ref("propose", `,"terms":{"k":1},"valid_until":`+fmt.Sprint(t0+100)),
		"propose counter set":   ref("propose", `,"base":`+q(id(50))+`,"set":{"price":420000}`),
		"propose counter unset": ref("propose", `,"base":`+q(id(50))+`,"unset":["spot"]`),
		"propose counter both":  ref("propose", `,"base":`+q(id(50))+`,"set":{"price":1},"unset":["spot"],"valid_until":`+fmt.Sprint(t0+100)),
		"accept":                ref("accept", ""),
		"accept proposal":       ref("accept", `,"proposal":`+q(id(50))),
		"decline no code":       ref("decline", `,"code":"no_fit"`),
		"decline all codes":     ref("decline", `,"code":"timeout"`),
		"decline reason 280":    ref("decline", `,"code":"human","reason":`+q(strings.Repeat("不", 280))),
		"withdraw":              ref("withdraw", ""),
		"confirm":               ref("confirm", ""),
		"confirm proposal":      ref("confirm", `,"proposal":`+q(id(50))),
		"reveal":                ref("reveal", `,"fields":{"contact":"微信"}`),
		"reveal 16 fields":      ref("reveal", `,"fields":`+bigFields(16)),
	}
	for name, c := range good {
		m, err := Parse(env(2, pkB, t0, c))
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else if m.Ref != intentID {
			t.Errorf("%s: ref %q", name, m.Ref)
		}
	}
	for _, code := range []string{"no_fit", "terms", "human", "safety", "busy", "timeout"} {
		if _, err := Parse(env(2, pkB, t0, ref("decline", `,"code":`+q(code)))); err != nil {
			t.Errorf("decline code %s: %v", code, err)
		}
	}
	bad := map[string]string{
		"respond no fields":           ref("respond", `,"via":"agent"`),
		"respond empty fields":        ref("respond", `,"fields":{},"via":"agent"`),
		"respond 17 fields":           ref("respond", `,"fields":`+bigFields(17)+`,"via":"agent"`),
		"respond no via":              ref("respond", `,"fields":{"k":"v"}`),
		"respond bad via":             ref("respond", `,"fields":{"k":"v"},"via":"bot"`),
		"respond ask 9":               ref("respond", `,"fields":{"k":"v"},"ask":["a1","a2","a3","a4","a5","a6","a7","a8","a9"],"via":"agent"`),
		"respond ask dup":             ref("respond", `,"fields":{"k":"v"},"ask":["a","a"],"via":"agent"`),
		"respond ask bad key":         ref("respond", `,"fields":{"k":"v"},"ask":["Bad"],"via":"agent"`),
		"respond null value":          ref("respond", `,"fields":{"k":null},"via":"agent"`),
		"respond float value":         ref("respond", `,"fields":{"k":1.5},"via":"agent"`),
		"disclose round 0":            ref("disclose", `,"round":0,"fields":{"k":"v"}`),
		"disclose round 5":            ref("disclose", `,"round":5,"fields":{"k":"v"}`),
		"disclose no round":           ref("disclose", `,"fields":{"k":"v"}`),
		"disclose no fields":          ref("disclose", `,"round":1`),
		"disclose with via":           ref("disclose", `,"round":1,"fields":{"k":"v"},"via":"agent"`),
		"propose neither":             ref("propose", ``),
		"propose empty terms":         ref("propose", `,"terms":{}`),
		"propose terms+base":          ref("propose", `,"terms":{"k":1},"base":`+q(id(50))),
		"propose base only":           ref("propose", `,"base":`+q(id(50))),
		"propose base+empty":          ref("propose", `,"base":`+q(id(50))+`,"set":{},"unset":[]`),
		"propose base short":          ref("propose", `,"base":"abc","set":{"k":1}`),
		"propose base uppercase":      ref("propose", `,"base":"`+strings.Repeat("A", 64)+`","set":{"k":1}`),
		"propose set+unset key":       ref("propose", `,"base":`+q(id(50))+`,"set":{"k":1},"unset":["k"]`),
		"propose unset 17":            ref("propose", `,"base":`+q(id(50))+`,"unset":[`+unset17()+`]`),
		"propose set 17":              ref("propose", `,"base":`+q(id(50))+`,"set":`+bigFields(17)),
		"propose empty set + unset":   ref("propose", `,"base":`+q(id(50))+`,"set":{},"unset":["spot"]`),
		"propose terms + empty base":  ref("propose", `,"terms":{"k":1},"base":""`),
		"propose terms + empty unset": ref("propose", `,"terms":{"k":1},"unset":[]`),
		"accept empty proposal":       ref("accept", `,"proposal":""`),
		"confirm empty proposal":      ref("confirm", `,"proposal":""`),
		"confirm proposal short":      ref("confirm", `,"proposal":"abc"`),
		"decline no_fit reason":       ref("decline", `,"code":"no_fit","reason":"too old"`),
		"respond ask empty":           ref("respond", `,"fields":{"k":"v"},"ask":[],"via":"agent"`),
		"propose unset dup":           ref("propose", `,"base":`+q(id(50))+`,"unset":["k","k"]`),
		"propose unset bad key":       ref("propose", `,"base":`+q(id(50))+`,"unset":["Bad"]`),
		"propose valid_until at":      ref("propose", `,"terms":{"k":1},"valid_until":`+fmt.Sprint(t0)),
		"propose valid_until before":  ref("propose", `,"terms":{"k":1},"valid_until":`+fmt.Sprint(t0-1)),
		"accept proposal short":       ref("accept", `,"proposal":"abc"`),
		"decline no code":             ref("decline", ""),
		"decline bad code":            ref("decline", `,"code":"angry"`),
		"decline reason 281":          ref("decline", `,"code":"busy","reason":`+q(strings.Repeat("不", 281))),
		"confirm extra":               ref("confirm", `,"fields":{"k":"v"}`),
		"reveal no fields":            ref("reveal", ""),
		"reveal empty fields":         ref("reveal", `,"fields":{}`),
		"withdraw extra":              ref("withdraw", `,"code":"busy"`),
		"ref uppercase":               `{"v":2,"type":"accept","intent":"` + strings.Repeat("A", 64) + `"}`,
		"ref short":                   `{"v":2,"type":"accept","intent":"abc"}`,
		"ref missing":                 `{"v":2,"type":"withdraw"}`,
		"unknown type":                `{"v":2,"type":"poke","intent":"` + intentID + `"}`,
		"version 1":                   `{"v":1,"type":"accept","intent":"` + intentID + `"}`,
		"version 3":                   `{"v":3,"type":"accept","intent":"` + intentID + `"}`,
	}
	for name, c := range bad {
		if _, err := Parse(env(2, pkB, t0, c)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// bigFields builds a fields map with n entries of distinct valid keys.
func bigFields(n int) string {
	m := map[string]any{}
	for i := 0; i < n; i++ {
		m[fmt.Sprintf("k%02d", i)] = 1
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// TestScenarioExamplesParse parses the example messages of 02 with the
// placeholders replaced by deterministic hex IDs, at a created_at consistent
// with the examples' timestamps.
func TestScenarioExamplesParse(t *testing.T) {
	const at = int64(1_796_700_000)
	repl := strings.NewReplacer("<I1>", id(11), "<P1>", id(12), "<I2>", id(21), "<P2>", id(22), "<I3>", id(31))
	bodies := []string{
		// meal ①-④
		`{"v":2,"type":"intent","category":"meal","pv":1,"summary":"周六晚徐汇火锅，找 2–3 人，人均 150 内，AA","window":{"from":1797069600,"to":1797080400},"area":"上海·徐汇","geo":"wtw3e","party":{"min":3,"max":4},"expires_at":1797066000,"offer":{"cuisine":["hotpot"],"budget":[0,15000],"cur":"cny","split":"aa"},"via":"agent"}`,
		`{"v":2,"type":"respond","intent":"<I1>","fields":{"diet":["no_spicy"],"free":[1797069600,1797080400]},"via":"agent"}`,
		`{"v":2,"type":"propose","intent":"<I1>","terms":{"time":1797071400,"venue":"汇金广场 5 楼·山城火锅","venue_kind":"mall","cuisine":["hotpot"],"diet":["no_spicy"],"budget":15000,"cur":"cny","split":"aa","party":3}}`,
		`{"v":2,"type":"accept","intent":"<I1>","proposal":"<P1>"}`,
		`{"v":2,"type":"confirm","intent":"<I1>","proposal":"<P1>"}`,
		// trade ①-⑥
		`{"v":2,"type":"intent","category":"trade","pv":1,"role":"sell","summary":"出 MacBook Air M2 16G/512G，4500，徐汇面交","window":{"from":1796700000,"to":1797304800},"area":"上海·徐汇","geo":"wtw3e","expires_at":1797304800,"offer":{"item":"MacBook Air M2 16G/512G","cat":"laptop","price":450000,"cur":"cny","nego":true,"method":["meet"]},"need":[["method","has","meet"]],"via":"agent"}`,
		`{"v":2,"type":"respond","intent":"<I2>","fields":{"method":["meet"],"pay_when":"on_meet"},"ask":["cond","defects","inspect"],"via":"agent"}`,
		`{"v":2,"type":"disclose","intent":"<I2>","round":1,"fields":{"cond":"good","defects":"A 面有一道划痕","inspect":true}}`,
		`{"v":2,"type":"propose","intent":"<I2>","terms":{"price":400000,"cur":"cny","method":"meet","time":1797055200,"spot_kind":"metro","inspect":true,"pay_when":"on_meet"}}`,
		`{"v":2,"type":"propose","intent":"<I2>","base":"<P1>","set":{"price":420000,"spot":"徐家汇地铁站 9 号口"}}`,
		`{"v":2,"type":"accept","intent":"<I2>","proposal":"<P2>"}`,
		`{"v":2,"type":"reveal","intent":"<I2>","fields":{"contact":"微信 jason_sh"}}`,
		// date ①-⑤
		`{"v":2,"type":"intent","category":"date","pv":1,"summary":"在上海，喜欢徒步和看展，认真找对象","area":"上海","geo":"wtw3","expires_at":1797909600,"offer":{"seek":"partner","interests":["徒步","看展"]},"via":"agent"}`,
		`{"v":2,"type":"respond","intent":"<I3>","fields":{"seek":"partner","gender":"f","age_band":"25_29","interests":["徒步","露营"]},"ask":["gender","age_band"],"via":"agent"}`,
		`{"v":2,"type":"disclose","intent":"<I3>","round":1,"fields":{"gender":"m","age_band":"30_34"},"ask":["smoke"]}`,
		`{"v":2,"type":"disclose","intent":"<I3>","round":1,"fields":{"smoke":"no","edu":"bachelor"},"ask":["job_field"]}`,
		`{"v":2,"type":"disclose","intent":"<I3>","round":2,"fields":{"job_field":"tech"}}`,
		`{"v":2,"type":"decline","intent":"<I3>","code":"human"}`,
	}
	for i, b := range bodies {
		author := pkA
		if strings.Contains(b, `"type":"intent"`) == false {
			author = pkB
		}
		if _, err := Parse(env(100+i, author, at, repl.Replace(b))); err != nil {
			t.Errorf("example %d: %v\n%s", i, err, b)
		}
	}
}

func unset17() string {
	keys := make([]string, 17)
	for i := range keys {
		keys[i] = fmt.Sprintf(`"k%02d"`, i)
	}
	return strings.Join(keys, ",")
}

// TestEveryReplyChecksIntentRef: each reply type rejects a missing, short or
// uppercase intent reference (propose used to skip the check).
func TestEveryReplyChecksIntentRef(t *testing.T) {
	bodies := map[string]string{
		"respond":  `,"fields":{"k":"v"},"via":"agent"`,
		"disclose": `,"round":1,"fields":{"k":"v"}`,
		"propose":  `,"terms":{"price":1}`,
		"accept":   ``,
		"decline":  `,"code":"busy"`,
		"withdraw": ``,
		"confirm":  ``,
		"reveal":   `,"fields":{"k":"v"}`,
	}
	for typ, extra := range bodies {
		if _, err := Parse(env(2, pkB, t0, fmt.Sprintf(`{"v":2,"type":%q,"intent":%q%s}`, typ, intentID, extra))); err != nil {
			t.Fatalf("%s good: %v", typ, err)
		}
		for name, ref := range map[string]string{"missing": "", "short": `,"intent":"abc"`, "uppercase": `,"intent":"` + strings.Repeat("A", 64) + `"`} {
			c := fmt.Sprintf(`{"v":2,"type":%q%s%s}`, typ, ref, extra)
			if _, err := Parse(env(2, pkB, t0, c)); err == nil {
				t.Errorf("%s with %s intent: accepted", typ, name)
			}
		}
	}
}
