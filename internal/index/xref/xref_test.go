package xref

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// loadProject extracts every file under testdata/project, taking the
// first path element as the module.
func loadProject(t *testing.T) []File {
	t.Helper()
	root := filepath.Join("testdata", "project")
	var files []File
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(strings.TrimPrefix(p, root+string(filepath.Separator)))
		r := Extract(rel, b, Options{})
		files = append(files, File{Path: rel, Module: strings.SplitN(rel, "/", 2)[0], Facts: r.Facts, Defs: r.Defs})
		return nil
	})
	require.NoError(t, err)
	return files
}

func flowByTitle(t *testing.T, flows []Flow, title string) Flow {
	t.Helper()
	for _, f := range flows {
		if f.Title == title {
			return f
		}
	}
	var titles []string
	for _, f := range flows {
		titles = append(titles, f.Title)
	}
	t.Fatalf("no flow %q among %q", title, titles)
	return Flow{}
}

func roles(f Flow) map[string][]string {
	out := map[string][]string{}
	for _, m := range f.Members {
		out[m.Role] = append(out[m.Role], m.Path)
	}
	return out
}

func TestProjectHTTPFlows(t *testing.T) {
	t.Parallel()
	g := Build(loadProject(t))

	// Context path from application.yml + class prefix built from
	// constants + method path, matched to an Angular call whose base comes
	// from environment.ts and a readonly field.
	f := flowByTitle(t, g.Flows, "GET /api/v1/schedules/{}")
	r := roles(f)
	require.Equal(t, []string{"api/src/main/groovy/app/ScheduleController.groovy"}, r[RoleServer])
	require.Equal(t, []string{"client/src/app/schedule.service.ts"}, r[RoleClient])
	require.Empty(t, f.Issues, "Schedule and ScheduleDto agree on their fields")

	// Array paths and RequestMapping methods.
	require.Len(t, roles(flowByTitle(t, g.Flows, "PUT /api/v1/schedules/{}/publish"))[RoleClient], 1)
	push := flowByTitle(t, g.Flows, "PUT /api/v1/schedules/{}/push")
	require.True(t, push.Unused)

	// A call to nothing.
	old := flowByTitle(t, g.Flows, "GET /api/v0/old")
	require.True(t, old.Unmatched)
}

func TestProjectAMQPFlowsAndDrift(t *testing.T) {
	t.Parallel()
	g := Build(loadProject(t))

	// Publisher: exchange and routing key from @Value properties.
	// Binding: BindingBuilder with bean parameters, topic pattern.
	// Listener: queue from a constant in another class.
	f := flowByTitle(t, g.Flows, "queue playout.schedule")
	r := roles(f)
	require.Equal(t, []string{"api/src/main/groovy/app/PlayoutPublisher.groovy"}, r[RolePublish])
	require.Equal(t, []string{"playout/src/main/groovy/playout/ScheduleListener.groovy"}, r[RoleConsume])
	require.Equal(t, []string{"playout/src/main/groovy/playout/RabbitConfig.groovy"}, r[RoleBind])
	issues := strings.Join(f.Issues, "\n")
	require.Contains(t, issues, "has channel, missing from ScheduleUpdated (playout/")
	require.Contains(t, issues, "has durationSeconds, missing from ScheduleUpdated (api/")

	// The default exchange routes by queue name; @QueueBinding declares
	// the queue inline.
	ping := flowByTitle(t, g.Flows, "queue playout.ping")
	require.Len(t, roles(ping)[RolePublish], 1)
	require.Len(t, roles(ping)[RoleConsume], 1)
}

func TestSelect(t *testing.T) {
	t.Parallel()
	g := Build(loadProject(t))
	titles := func(fs []Flow) []string {
		var out []string
		for _, f := range fs {
			out = append(out, f.Title)
		}
		return out
	}
	require.Equal(t, []string{"GET /api/v1/schedules/{}"}, titles(g.Select("GET /schedules/{id}", "")))
	require.Contains(t, titles(g.Select("ScheduleUpdated", "")), "queue playout.schedule")
	require.Contains(t, titles(g.Select("playout.events", "")), "queue playout.schedule")
	require.Contains(t, titles(g.Select("ScheduleListener.groovy:9", "")), "queue playout.schedule")
	require.Empty(t, g.Select("ScheduleUpdated", KindHTTP))

	check := titles(g.Check(false))
	require.Contains(t, check, "GET /api/v0/old")
	require.Contains(t, check, "queue playout.schedule")
	require.NotContains(t, check, "PUT /api/v1/schedules/{}/push")
	require.Contains(t, titles(g.Check(true)), "PUT /api/v1/schedules/{}/push")
}

func extract(p, src string) Result { return Extract(p, []byte(src), Options{}) }

func single(t *testing.T, files ...File) *Graph {
	t.Helper()
	return Build(files)
}

func TestJavaSpringAndFeign(t *testing.T) {
	t.Parallel()
	server := extract("svc/src/Ctl.java", `
@RestController
@RequestMapping({"/a", "/b"})
public class Ctl {
    private static final String ITEMS = "/items";

    @GetMapping(path = ITEMS + "/{id}")
    public ResponseEntity<Item> get(@PathVariable String id) { return null; }

    @RequestMapping(value = "/x", method = {RequestMethod.GET, RequestMethod.POST})
    public void x() {}
}`)
	client := extract("web/src/Api.java", `
@FeignClient(name = "svc", path = "/a")
public interface Api {
    @GetMapping("/items/{id}")
    Item get(@PathVariable("id") String id);
}`)
	g := single(t, File{Path: "svc/src/Ctl.java", Module: "svc", Facts: server.Facts, Defs: server.Defs},
		File{Path: "web/src/Api.java", Module: "web", Facts: client.Facts, Defs: client.Defs})
	require.Len(t, roles(flowByTitle(t, g.Flows, "GET /a/items/{}"))[RoleClient], 1)
	flowByTitle(t, g.Flows, "GET /b/items/{}")
	flowByTitle(t, g.Flows, "POST /b/x")
}

func TestKotlinAndRestTemplate(t *testing.T) {
	t.Parallel()
	r := extract("a/Ctl.kt", `
@RestController
@RequestMapping("/k")
class Ctl(private val rest: RestTemplate) {
    companion object { const val BASE = "http://other:8080/z" }

    @PostMapping("/save")
    fun save(@RequestBody body: Thing): Thing = body

    fun call() = rest.getForObject("$BASE/items/1", Item::class.java)
}`)
	var server, client Fact
	for _, f := range r.Facts {
		if f.Role == RoleServer {
			server = f
		} else {
			client = f
		}
	}
	require.Equal(t, "Thing", server.Attrs["request"])
	g := Build([]File{{Path: "a/Ctl.kt", Module: "a", Facts: r.Facts, Defs: r.Defs}})
	f := flowByTitle(t, g.Flows, "GET /z/items/1")
	require.True(t, f.Unmatched)
	require.Equal(t, RoleClient, client.Role)
}

func TestExpressNestFastAPIGo(t *testing.T) {
	t.Parallel()
	cases := map[string]struct{ path, src, want string }{
		"express": {"srv/app.js", `const express = require('express'); const router = express.Router();
router.get('/users/:id', getUser);`, "GET /users/{}"},
		"nest": {"srv/u.controller.ts", `import { Controller, Get } from '@nestjs/common';
@Controller('users')
export class UsersController {
  @Get(':id')
  find(@Param('id') id: string) {}
}`, "GET /users/{}"},
		"fastapi": {"srv/main.py", `router = APIRouter(prefix="/users")

@router.get("/{user_id}")
async def get_user(user_id: int):
    return {}`, "GET /users/{}"},
		"flask": {"srv/app.py", `@app.route("/items/<int:id>", methods=["PUT"])
def put_item(id):
    pass`, "PUT /items/{}"},
		"go": {"srv/main.go", `func main() {
	mux.HandleFunc("GET /users/{id}", getUser)
	api := r.Group("/api")
	api.POST("/items", createItem)
}`, "GET /users/{}"},
	}
	for name, c := range cases {
		r := extract(c.path, c.src)
		g := Build([]File{{Path: c.path, Module: "srv", Facts: r.Facts, Defs: r.Defs}})
		flowByTitle(t, g.Flows, c.want)
		if name == "go" {
			flowByTitle(t, g.Flows, "POST /api/items")
		}
	}
}

func TestKafkaAndStream(t *testing.T) {
	t.Parallel()
	prod := extract("a/P.java", `
class P {
    private final KafkaTemplate<String, Evt> kafkaTemplate;
    void go(Evt e) { kafkaTemplate.send("orders", e); }
    void bridge() { streamBridge.send("out-binding", new Evt()); }
    private StreamBridge streamBridge;
}`)
	cons := extract("b/C.java", `
class C {
    @KafkaListener(topics = "orders")
    void on(Evt e) {}

    @Bean
    public Consumer<Evt> handle() { return e -> {}; }
}`)
	props := extractProps("b/application.yml", []byte("spring:\n  cloud:\n    stream:\n      bindings:\n        handle-in-0:\n          destination: evts\n"))
	propsA := extractProps("a/application.yml", []byte("spring:\n  cloud:\n    stream:\n      bindings:\n        out-binding:\n          destination: evts\n"))
	g := Build([]File{
		{Path: "a/P.java", Module: "a", Facts: prod.Facts, Defs: prod.Defs},
		{Path: "a/application.yml", Module: "a", Defs: propsA},
		{Path: "b/C.java", Module: "b", Facts: cons.Facts, Defs: cons.Defs},
		{Path: "b/application.yml", Module: "b", Defs: props},
	})
	k := flowByTitle(t, g.Flows, "kafka orders")
	require.Len(t, roles(k)[RolePublish], 1)
	s := flowByTitle(t, g.Flows, "stream evts")
	require.Len(t, roles(s)[RolePublish], 1)
	require.Len(t, roles(s)[RoleConsume], 1)
}

func TestCustomRules(t *testing.T) {
	t.Parallel()
	consumer := Rule{Name: "cmd-handler", Kind: "command", Role: RoleConsumer, Files: "**/*.groovy", Pattern: `@PlayoutCommand\(\s*'(?P<key>[^']+)'`}
	provider := Rule{Name: "cmd-send", Kind: "command", Role: RoleProvider, Pattern: `commandBus\.send\(\s*'(?P<key>[^']+)'`}
	require.NoError(t, consumer.Compile())
	require.NoError(t, provider.Compile())
	opts := Options{Rules: []Rule{consumer, provider}}
	a := Extract("api/X.groovy", []byte("def x() {\n  commandBus.send('start', [:])\n}"), opts)
	b := Extract("playout/H.groovy", []byte("@PlayoutCommand('start')\ndef onStart() {}"), opts)
	g := Build([]File{{Path: "api/X.groovy", Module: "api", Facts: a.Facts}, {Path: "playout/H.groovy", Module: "playout", Facts: b.Facts}})
	f := flowByTitle(t, g.Flows, "command start")
	require.Len(t, f.Members, 2)

	bad := Rule{Kind: "x", Role: RoleProvider, Pattern: `no groups`}
	require.Error(t, bad.Compile())
}

func TestUnresolvedIsApproximate(t *testing.T) {
	t.Parallel()
	r := extract("c/s.ts", `export class S {
  constructor(private http: HttpClient, private cfg: Config) {}
  load() { return this.http.get(this.cfg.url() + '/things/' + id); }
}`)
	g := Build([]File{{Path: "c/s.ts", Module: "c", Facts: r.Facts, Defs: r.Defs}})
	require.Equal(t, 1, g.Approximate)
	f := flowByTitle(t, g.Flows, "GET {base}/things/{}")
	require.Equal(t, "base URL unknown", f.Members[0].Approx)
}

func TestTopicMatch(t *testing.T) {
	t.Parallel()
	require.True(t, topicMatch("schedule.*", "schedule.updated"))
	require.False(t, topicMatch("schedule.*", "schedule.updated.now"))
	require.True(t, topicMatch("schedule.#", "schedule.updated.now"))
	require.True(t, topicMatch("#", "anything.at.all"))
	require.True(t, topicMatch("*.updated", "slot.updated"))
	require.False(t, topicMatch("a.b", "a.c"))
}

func TestParseExpr(t *testing.T) {
	t.Parallel()
	e := parseExpr(`BASE + "/x/${a.b}" + 'y'`, langGroovy)
	require.Equal(t, Expr{{K: Ref, S: "BASE"}, {K: Lit, S: "/x/"}, {K: Ref, S: "a.b"}, {K: Lit, S: "y"}}, e)
	e = parseExpr(`"${app.queue:fallback}"`, langJava)
	require.Equal(t, Expr{{K: Prop, S: "app.queue", Def: "fallback", HasDef: true}}, e)
	e = parseExpr("`${environment.apiUrl}/items/${id}`", langTS)
	require.Equal(t, Expr{{K: Ref, S: "environment.apiUrl"}, {K: Lit, S: "/items/"}, {K: Ref, S: "id"}}, e)
	e = parseExpr(`exchange.getName()`, langJava)
	require.Equal(t, Expr{{K: Bean, S: "exchange"}}, e)
}
