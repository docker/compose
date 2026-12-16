/*
   Copyright 2026 Docker Compose CLI authors

   Licensed under the Apache License, Version 2.0 (the "License");
   you may not use this file except in compliance with the License.
   You may obtain a copy of the License at

       http://www.apache.org/licenses/LICENSE-2.0

   Unless required by applicable law or agreed to in writing, software
   distributed under the License is distributed on an "AS IS" BASIS,
   WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
   See the License for the specific language governing permissions and
   limitations under the License.
*/

package fake

import (
	"fmt"
	"time"

	"github.com/docker/compose/v5/internal/tui/client"
)

// Clock is the fixed instant the Shop fixture is frozen at.
var Clock = time.Date(2026, 12, 14, 14, 6, 22, 0, time.Local)

// ShopRef is the project of the evaluation fixture (UX_PROPOSALS §1.5).
var ShopRef = client.Ref{Name: "shop", WorkingDir: "/home/lea/src/shop", ConfigFiles: []string{"/home/lea/src/shop/compose.yaml", "/home/lea/src/shop/compose.override.yaml"}}

func ctrs(project, svc string, n int, st client.State, status string, ports ...client.Port) []client.Container {
	var out []client.Container
	for i := 1; i <= n; i++ {
		out = append(out, client.Container{
			ID: fmt.Sprintf("%s%s%d", project, svc, i), Name: fmt.Sprintf("%s-%s-%d", project, svc, i), Number: i,
			State: st, Status: status, Created: Clock.Add(-10 * time.Minute), Ports: ports,
		})
	}
	return out
}

func shopSnapshot() client.Snapshot {
	web := client.Port{Host: "0.0.0.0", Public: 8080, Target: 8080, Proto: "tcp"}
	svcs := []client.Service{
		{
			Name: "api", Image: "shop-api:dev", Built: true, Desired: 1, Healthcheck: "curl -fsS http://localhost:8080/health",
			DependsOn: []client.Dependency{
				{Service: "db", Condition: "service_healthy", Required: true},
				{Service: "cache", Condition: "service_started", Required: true},
				{Service: "queue", Condition: "service_healthy", Required: true},
			},
			Watch:      []client.WatchRule{{Action: "sync", Path: "./api", Target: "/app"}, {Action: "rebuild", Path: "go.mod"}},
			Containers: ctrs("shop", "api", 1, client.StateUnhealthy, "Up 2 minutes (unhealthy)", web), Since: Clock.Add(-2*time.Minute - 14*time.Second),
		},
		{Name: "cache", Image: "redis:7", Desired: 1, Healthcheck: "redis-cli ping", Containers: ctrs("shop", "cache", 1, client.StateHealthy, "Up 10 minutes (healthy)")},
		{Name: "db", Image: "postgres:17", Desired: 1, Healthcheck: "pg_isready", Containers: ctrs("shop", "db", 1, client.StateHealthy, "Up 10 minutes (healthy)")},
		{Name: "mail", Image: "axllent/mailpit", Desired: 1, Containers: ctrs("shop", "mail", 1, client.StateRunning, "Up 10 minutes")},
		{
			Name: "proxy", Image: "traefik:v3", Desired: 1, Healthcheck: "traefik healthcheck",
			Containers: ctrs("shop", "proxy", 1, client.StateRunning, "Up 10 minutes",
				client.Port{Host: "0.0.0.0", Public: 80, Target: 80, Proto: "tcp"}, client.Port{Host: "0.0.0.0", Public: 443, Target: 443, Proto: "tcp"}),
		},
		{
			Name: "queue", Image: "rabbitmq:4-management", Desired: 1, Healthcheck: "rabbitmq-diagnostics -q ping",
			Containers: ctrs("shop", "queue", 1, client.StateStarting, "Up 41 seconds (health: starting)"), Since: Clock.Add(-41 * time.Second),
		},
		{
			Name: "web", Image: "shop-web:dev", Built: true, Desired: 1, Healthcheck: "wget -q --spider localhost:3000", Watch: []client.WatchRule{{Action: "sync", Path: "./web/src", Target: "/app/src"}},
			Containers: ctrs("shop", "web", 1, client.StateHealthy, "Up 10 minutes (healthy)", web),
		},
		{Name: "worker", Image: "shop-worker:dev", Desired: 2, Containers: ctrs("shop", "worker", 2, client.StateRunning, "Up 10 minutes")},
	}
	return client.Snapshot{Ref: ShopRef, Services: svcs, Loaded: true, Taken: Clock, Volumes: []string{"shop_dbdata", "shop_queue"}, Networks: []string{"shop_default"}}
}

func logAt(sec float64, svc, text string) client.LogLine {
	return client.LogLine{Time: Clock.Add(time.Duration((sec - 22) * float64(time.Second))), Service: svc, Replica: "shop-" + svc + "-1", Text: text}
}

func shopLogs() []client.LogLine {
	return []client.LogLine{
		logAt(0.120, "api", "INFO starting shop-api v0.14.2 (go1.26.11) env=dev"),
		logAt(0.124, "api", "INFO db: connected postgres://db:5432/shop pool=20"),
		logAt(0.131, "api", "ERROR amqp: dial tcp queue:5672: connect: connection refused (retry 1/∞ in 2s)"),
		logAt(0.902, "queue", "info Starting RabbitMQ 4.1.2 on Erlang 27.3 — booting 14 plugins"),
		logAt(1.230, "worker", "info worker[1] polling jobs queue=default concurrency=8"),
		logAt(2.133, "api", "ERROR amqp: dial tcp queue:5672: connect: connection refused (retry 2/∞ in 4s)"),
		logAt(2.510, "db", "LOG duration: 1.551 ms  statement: SELECT count(*) FROM jobs WHERE state = 'ready'"),
		logAt(3.004, "worker", "warn worker[2] job 8812 retrying: upstream api returned 503"),
		logAt(4.411, "api", "WARN http: GET /health 503 5001ms — dependency amqp not ready"),
		logAt(5.016, "proxy", "INF GET /api/products 200 14ms router=api@docker"),
		logAt(6.137, "api", "ERROR amqp: dial tcp queue:5672: connect: connection refused (retry 3/∞ in 8s)"),
		logAt(7.840, "queue", "info Ready to start client connection listeners"),
		logAt(9.913, "worker", "info worker[1] job 8810 done in 412ms (thumbnails: 6)"),
		logAt(10.221, "db", "LOG checkpoint starting: time"),
		logAt(12.004, "api", "WARN http: GET /health 503 5002ms — dependency amqp not ready"),
		logAt(13.388, "queue", "warn Waiting for Mnesia tables for 30000 ms, 9 retries left"),
		logAt(14.137, "api", "ERROR amqp: dial tcp queue:5672: connect: connection refused (retry 4/∞ in 16s)"),
		logAt(15.770, "mail", "INF [smtp] message 1f3a from orders@shop.test to lea@example.com (4.2 kB)"),
		logAt(17.250, "worker", "warn worker[2] job 8813 retrying: upstream api returned 503"),
		logAt(18.940, "proxy", "INF GET /api/cart 503 5003ms router=api@docker"),
		logAt(20.006, "db", "LOG duration: 0.912 ms  statement: UPDATE jobs SET state = 'running' WHERE id = 8814"),
		logAt(21.412, "api", "WARN http: GET /health 503 5001ms — dependency amqp not ready"),
		logAt(22.031, "queue", "info Server startup complete; 14 plugins started."),
	}
}

func shopInspection() client.Inspection {
	probe := func(sec float64, code int, out string) client.ProbeResult {
		return client.ProbeResult{Start: Clock.Add(time.Duration((sec - 22) * float64(time.Second))), Duration: 5 * time.Second, ExitCode: code, Output: out}
	}
	return client.Inspection{
		Container: "shop-api-1", Status: "unhealthy", FailStreak: 3,
		Probe: client.Probe{Test: "curl -fsS http://localhost:8080/health", Interval: 10 * time.Second, Timeout: 5 * time.Second, Retries: 3},
		Probes: []client.ProbeResult{
			probe(21, 22, "503 Service Unavailable"), probe(11, 22, "503 Service Unavailable"), probe(1, 28, "timeout after 5s"),
			{Start: Clock.Add(-31 * time.Second), Duration: 12 * time.Millisecond, ExitCode: 0, Output: "200 OK"},
		},
		StartedAt: Clock.Add(-2*time.Minute - 14*time.Second),
	}
}

// Shop returns a fake with the evaluation fixture: the shop project is the
// one of the working directory, with api unhealthy while queue starts; blog is
// stopped; mailer is healthy.
func Shop() *Fake {
	f := New()
	f.AddProject(client.ProjectSummary{Ref: ShopRef, Status: "running(9)", Running: 9}, shopSnapshot(), shopLogs(), "/home/lea/src/shop/compose.yaml")
	blog := client.Ref{Name: "blog", WorkingDir: "/home/lea/src/blog", ConfigFiles: []string{"/home/lea/src/blog/compose.yaml"}}
	f.AddProject(client.ProjectSummary{Ref: blog, Status: "exited(2)", Stopped: 2}, client.Snapshot{Loaded: true, Services: []client.Service{
		{Name: "app", Desired: 1, Containers: ctrs("blog", "app", 1, client.StateExited, "Exited (0) 2 days ago")},
		{Name: "db", Desired: 1, Containers: ctrs("blog", "db", 1, client.StateExited, "Exited (0) 2 days ago")},
	}}, nil, "/home/lea/src/blog/compose.yaml")
	mailer := client.Ref{Name: "mailer", WorkingDir: "/srv/mailer", ConfigFiles: []string{"/srv/mailer/docker-compose.yml"}}
	f.AddProject(client.ProjectSummary{Ref: mailer, Status: "running(1)", Running: 1}, client.Snapshot{Loaded: true, Services: []client.Service{
		{Name: "smtp", Desired: 1, Containers: ctrs("mailer", "smtp", 1, client.StateRunning, "Up 3 days")},
	}}, nil, "/srv/mailer/docker-compose.yml")
	f.SetHere(&ShopRef)
	f.SetInspection("shop", "api", shopInspection())
	ev := func(ago time.Duration, svc, action string) client.Event {
		return client.Event{Time: Clock.Add(-ago), Service: svc, Container: "shop-" + svc + "-1", Action: action}
	}
	var past []client.Event
	for i, svc := range []string{"cache", "db", "mail", "proxy", "queue", "web", "worker", "api"} {
		past = append(past, ev(10*time.Minute-time.Duration(i)*300*time.Millisecond, svc, "start"))
	}
	past = append(past, ev(2*time.Minute+14*time.Second, "api", "health_status: unhealthy"), ev(41*time.Second, "queue", "start"))
	f.SetHistory("shop", past...)
	const mib = 1 << 20
	for _, u := range []struct {
		id       string
		cpu      float64
		mem, lim uint64
	}{
		{"shopapi1", 38, 212, 512},
		{"shopcache1", 0.4, 9, 256},
		{"shopdb1", 2.1, 61, 1024},
		{"shopmail1", 0.1, 14, 128},
		{"shopproxy1", 0.3, 31, 128},
		{"shopqueue1", 64, 118, 1024},
		{"shopweb1", 1.2, 40, 512},
		{"shopworker1", 11, 96, 512},
		{"shopworker2", 9, 91, 512},
	} {
		f.SetStats(u.id, client.Usage{CPU: u.cpu, Mem: u.mem * mib, MemLimit: u.lim * mib})
	}
	return f
}
