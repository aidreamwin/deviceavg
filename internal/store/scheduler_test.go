package store

import (
	"context"
	"errors"
	"testing"

	"deviceavg/internal/local"
	"deviceavg/internal/model"
)

func TestPooledTasksUseOnlyIdleMatchingHardware(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	base := model.Sync{
		Name: "Runner", Version: "v1.0.0", Ready: true,
		Platform: model.Platform{Pool: "npu-v2", Device: "board", CPU: "cpu", OS: "linux", Release: "debian/13",
			Kernel: "6.12.0", Arch: "arm64"},
		Actions: []model.Action{{ID: "benchmark", Label: "NPU benchmark", Revision: local.Hash("benchmark-v1")}},
	}
	type runner struct {
		id, secret string
		model.Sync
	}
	addRunner := func(name, hardware string, input model.Sync) runner {
		t.Helper()
		ticket, err := db.NewTicket(ctx)
		if err != nil {
			t.Fatal(err)
		}
		enrollment := model.Enroll{ID: local.Random(12), Secret: local.Random(32), Ticket: ticket.Token}
		if err := db.Enroll(ctx, enrollment); err != nil {
			t.Fatal(err)
		}
		if err := db.Enroll(ctx, enrollment); err != nil {
			t.Fatalf("enrollment retry: %v", err)
		}
		if err := db.Enroll(ctx, model.Enroll{ID: local.Random(12), Secret: local.Random(32), Ticket: ticket.Token}); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("reused enrollment returned %v", err)
		}
		input.Name, input.Machine = name, local.Hash(hardware)
		if _, err := db.Sync(ctx, enrollment.Secret, input); err != nil {
			t.Fatal(err)
		}
		return runner{enrollment.ID, enrollment.Secret, input}
	}
	a := addRunner("A", "machine-a", base)
	b := addRunner("B", "machine-b", base)
	alias := addRunner("A duplicate registration", "machine-a", base)
	different := base
	different.Platform.Device = "other board"
	otherBoard := addRunner("Different board", "machine-c", different)
	different = base
	different.Platform.Kernel = "6.13.0"
	otherSystem := addRunner("Different system", "machine-d", different)
	different = base
	different.Actions = []model.Action{{ID: "benchmark", Label: "NPU benchmark", Revision: local.Hash("benchmark-v2")}}
	otherTest := addRunner("Different test", "machine-e", different)

	submit := func() string {
		t.Helper()
		job, err := db.AddJob(ctx, a.id, model.Command, model.Pool, "benchmark", "")
		if err != nil {
			t.Fatal(err)
		}
		if job.RunnerID != "" || job.Status != model.Queued {
			t.Fatalf("new pooled job %+v", job)
		}
		return job.ID
	}
	claim := func(r runner, expected string) model.SyncReply {
		t.Helper()
		reply, err := db.Sync(ctx, r.secret, r.Sync)
		if err != nil {
			t.Fatal(err)
		}
		if expected == "" {
			if reply.Job != nil {
				t.Fatalf("%s unexpectedly received %+v", r.Name, reply.Job)
			}
		} else if reply.Job == nil || reply.Job.ID != expected || reply.Job.RunnerID != r.id {
			t.Fatalf("%s received %+v, want job %s", r.Name, reply.Job, expected)
		}
		return reply
	}

	first := submit()
	claim(a, first)
	second, third := submit(), submit()
	claim(a, first) // The Hub can redeliver a reply lost before the Runner saved it.
	claim(alias, "")
	claim(otherBoard, "")
	claim(otherSystem, "")
	claim(otherTest, "")
	a.Ready = false
	claim(a, "")
	claim(b, second)

	waiting, err := db.Job(ctx, third)
	if err != nil || waiting.Status != model.Queued {
		t.Fatalf("all matching devices busy, job should be queued: %+v %v", waiting, err)
	}
	b.Ready = false
	claim(b, "")
	alias.Result = &model.Result{ID: first, Success: true}
	if _, err := db.Sync(ctx, alias.secret, alias.Sync); !errors.Is(err, ErrConflict) {
		t.Fatalf("another Runner posted a result: %v", err)
	}

	a.Ready = true
	a.Result = &model.Result{ID: first, Success: true, Output: "done"}
	if reply := claim(a, third); reply.Ack != first {
		t.Fatalf("task result was not acknowledged: %+v", reply)
	}
	if reply := claim(a, third); reply.Ack != first {
		t.Fatalf("duplicate result was not acknowledged: %+v", reply)
	}
	finished, err := db.Job(ctx, first)
	if err != nil || finished.Status != model.Succeeded || finished.Result.Output != "done" {
		t.Fatalf("saved result: %+v %v", finished, err)
	}

	// Both machines release their running test and race for one queued task.
	fourth := submit()
	a.Result, b.Result, b.Ready = &model.Result{ID: third}, &model.Result{ID: second}, true
	type response struct {
		model.SyncReply
		error
	}
	responses := make(chan response, 2)
	for _, r := range []runner{a, b} {
		go func() {
			reply, err := db.Sync(ctx, r.secret, r.Sync)
			responses <- response{reply, err}
		}()
	}
	claims := 0
	for range 2 {
		result := <-responses
		if result.error != nil {
			t.Fatal(result.error)
		}
		if result.Job != nil {
			if result.Job.ID != fourth {
				t.Fatalf("unexpected concurrent assignment: %+v", result.Job)
			}
			claims++
		}
	}
	if claims != 1 {
		t.Fatalf("concurrent assignment happened %d times", claims)
	}
}
