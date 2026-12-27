package task

import "testing"

// A task on a custom model keeps the model it was taken on (model_ref),
// even when the line switches to another model later; /status says which
// model each line and task is on.
func TestCustomModelRef(t *testing.T) {
	e := newEnv(t)
	e.exec(t, `INSERT INTO executor_profile (id, executor, cli_path, cli_version, home_dir, model, login_state, git_run_check, plain_run_check, updated_at)
		VALUES (3, 'custom', 'custom:cm-a', '', '', 'cm-a', 'passed', 'passed', 'passed', 0),
		       (4, 'custom', 'custom:cm-b', '', '', 'cm-b', 'passed', 'passed', 'passed', 0)`)
	e.exec(t, `UPDATE workspace SET executor='custom' WHERE id IN (4, 5)`)
	e.exec(t, `UPDATE setup_profile SET executor_profile_id=3 WHERE id=2`)

	in := e.submit(t, MessageInput{BindingID: dingCodex, ForceNew: true})
	task, err := e.s.Task(e.ctx, in.TaskID)
	if err != nil || task.Executor != Custom || task.ModelRef != "cm-a" {
		t.Fatalf("task %+v %v", task, err)
	}
	// The line moves to cm-b: the task stays on cm-a.
	e.exec(t, `UPDATE setup_profile SET executor_profile_id=4 WHERE id=2`)
	run, err := e.s.Run(e.ctx, in.RunID)
	if err != nil || run.Model != "cm-a" || run.Effort != "" {
		t.Fatalf("run model %q effort %q %v", run.Model, run.Effort, err)
	}
	st, err := e.s.Status(e.ctx, dingCodex)
	if err != nil {
		t.Fatal(err)
	}
	var line LineStatus
	for _, l := range st.Lines {
		if l.Channel == "dingtalk" {
			line = l
		}
	}
	if line.Executor != Custom || line.ModelRef != "cm-b" {
		t.Errorf("line %+v", line)
	}
	if len(st.Tasks) != 1 || st.Tasks[0].ModelRef != "cm-a" || st.Tasks[0].Executor != Custom {
		t.Errorf("tasks %+v", st.Tasks)
	}
	for _, l := range st.Lines {
		if l.Executor == Kiro && l.ModelRef != "" {
			t.Errorf("a Kiro line has a model ref: %+v", l)
		}
	}
	if !Custom.WaitsInProcess() {
		t.Error("a custom model's judge waits in the run")
	}
	// A Kiro task has none.
	k := e.newTask(t, Kiro)
	if kt, _ := e.s.Task(e.ctx, k.TaskID); kt.ModelRef != "" {
		t.Errorf("Kiro task model_ref %q", kt.ModelRef)
	}
}
