package dao

import (
	"fmt"
	"path/filepath"

	"github.com/jedib0t/go-pretty/v6/text"
)

type TaskNode struct {
	ID       string
	TaskRefs []TaskRef
	Visiting bool
}

type TaskLink struct {
	A TaskNode
	B TaskNode
}

// Perform a depth-first search for tasks
// The following nomenclature is used:
//
// tasks: <-- root context
//
//	b: <-- root task
//		tasks: <-- child context
//			- task: a <-- child task
//			  env:
//			    foo: bar
func dfsTask(task *Task, tn *TaskNode, tm map[string]*TaskNode, cycles *[]TaskLink, cr *ConfigResources) {
	tn.Visiting = true

	// For each task ref, create a node
	for i := range tn.TaskRefs {
		var tnn TaskNode
		v, exists := tm[tn.TaskRefs[i].Task]
		if exists {
			tnn = *v
		} else {
			tnn = TaskNode{
				ID:       tn.TaskRefs[i].Task,
				Visiting: false,
			}
			tm[tnn.ID] = &tnn
		}

		// Found cyclic dependency
		if tnn.Visiting {
			c := TaskLink{
				A: *tn,
				B: tnn,
			}

			*cycles = append(*cycles, c)
			break
		}

		if tn.TaskRefs[i].Cmd != "" {
			// name: <name> <-- task
			// tasks:
			//   - cmd: <cmd> <-- tn.TaskRefs[i].Cmd

			local := task.Local
			if tn.TaskRefs[i].Local != nil {
				local = *tn.TaskRefs[i].Local
			}

			tty := task.TTY
			if tn.TaskRefs[i].TTY != nil {
				tty = *tn.TaskRefs[i].TTY
			}

			ignoreErrors := task.Spec.IgnoreErrors
			if tn.TaskRefs[i].IgnoreErrors != nil {
				ignoreErrors = *tn.TaskRefs[i].IgnoreErrors
			}

			ref := tn.TaskRefs[i]
			envs := MergeEnvs(ref.Envs, task.Envs, ref.inherited.Envs)

			localDir := SelectFirstNonEmpty(ref.LocalDir, task.ResolvedLocalDir(), ref.inherited.LocalDir)
			remoteDir := SelectFirstNonEmpty(ref.RemoteDir, task.RemoteDir, ref.inherited.RemoteDir)
			shell := SelectFirstNonEmpty(ref.Shell, task.Shell, ref.inherited.Shell)
			become := firstBool(ref.Become, task.Become, ref.inherited.Become)
			becomeUser := SelectFirstNonEmpty(ref.BecomeUser, task.BecomeUser, ref.inherited.BecomeUser)

			// A command defaults to the folder of the config file that has it
			context := task.context
			if ref.context != "" {
				context = ref.context
			}

			childTask := TaskCmd{
				ID:           tn.TaskRefs[i].Task,
				Name:         tn.TaskRefs[i].Name,
				Desc:         tn.TaskRefs[i].Desc,
				Register:     tn.TaskRefs[i].Register,
				RootDir:      filepath.Dir(context),
				LocalDir:     localDir,
				RemoteDir:    remoteDir,
				Shell:        shell,
				Become:       become,
				BecomeUser:   becomeUser,
				Cmd:          tn.TaskRefs[i].Cmd,
				Envs:         envs,
				Local:        local,
				TTY:          tty,
				IgnoreErrors: ignoreErrors,
			}
			task.Tasks = append(task.Tasks, childTask)
		} else {
			// Reference command
			// tasks:
			//   a:
			//     ...
			//   b: <-- tn
			//     tasks:
			//       - task: a <-- tn.TaskRefs[i].Task

			childTask, err := cr.GetTask(tn.TaskRefs[i].Task)

			if err != nil {
				taskError := ResourceErrors[Task]{Resource: task, Errors: []error{err}}
				cr.TaskErrors = append(cr.TaskErrors, taskError)
				continue
			}

			if childTask.Cmd != "" {
				// tasks:
				//   a:
				//     cmd: <cmd>
				//   b:
				//     tasks:
				//       - task: a

				name := childTask.Name
				if tn.TaskRefs[i].Name != "" {
					name = tn.TaskRefs[i].Name
				}

				desc := childTask.Desc
				if tn.TaskRefs[i].Desc != "" {
					desc = tn.TaskRefs[i].Desc
				}

				local := childTask.Local
				if tn.TaskRefs[i].Local != nil {
					local = *tn.TaskRefs[i].Local
				}

				tty := childTask.TTY
				if tn.TaskRefs[i].TTY != nil {
					tty = *tn.TaskRefs[i].TTY
				}

				ignoreErrors := childTask.Spec.IgnoreErrors
				if tn.TaskRefs[i].IgnoreErrors != nil {
					ignoreErrors = *tn.TaskRefs[i].IgnoreErrors
				}

				// The reference, then the root task, then the referenced tasks in
				// between, from the root task's down, then the task with the cmd
				ref := tn.TaskRefs[i]
				envs := MergeEnvs(ref.Envs, task.Envs, ref.inherited.Envs, childTask.Envs)

				localDir := SelectFirstNonEmpty(ref.LocalDir, task.ResolvedLocalDir(), ref.inherited.LocalDir, childTask.ResolvedLocalDir())
				remoteDir := SelectFirstNonEmpty(ref.RemoteDir, task.RemoteDir, ref.inherited.RemoteDir, childTask.RemoteDir)
				shell := SelectFirstNonEmpty(ref.Shell, task.Shell, ref.inherited.Shell, childTask.Shell)
				become := firstBool(ref.Become, task.Become, ref.inherited.Become, childTask.Become)
				becomeUser := SelectFirstNonEmpty(ref.BecomeUser, task.BecomeUser, ref.inherited.BecomeUser, childTask.BecomeUser)

				// TODO: Should task.Register be set here?
				t := TaskCmd{
					ID:   childTask.ID,
					Name: name,
					Desc: desc,
					// The command defaults to the folder of the config file that
					// defines it
					RootDir:      filepath.Dir(childTask.context),
					LocalDir:     localDir,
					RemoteDir:    remoteDir,
					Shell:        shell,
					Become:       become,
					BecomeUser:   becomeUser,
					Cmd:          childTask.Cmd,
					Register:     tn.TaskRefs[i].Register,
					Envs:         envs,
					Local:        local,
					TTY:          tty,
					IgnoreErrors: ignoreErrors,
				}
				task.Tasks = append(task.Tasks, t)
			} else {
				// tasks:
				//   a:
				//     tasks:
				//       - task: d
				//   b:
				//     tasks:
				//       - task: a

				// Append new task refs to the tnn node and traverse those task refs
				// Make sure it's a copy and not reference since we may traverse
				// the same task in the same context and we don't want env variables
				// to be populated from previous traversals.
				tnn.TaskRefs = []TaskRef{}
				for _, k := range childTask.TaskRefs {
					// a: <-- referenced task (childTask)
					//   tasks:
					//     - task: c <-- k, an entry of a
					// b: <-- the root task
					//   tasks:
					//     - task: a <-- tn.TaskRefs[i]
					//
					// k keeps the values of the root task's entry, which come
					// first. Its own values and a's come after the root task's,
					// after those of the referenced tasks before a.
					ref := tn.TaskRefs[i]
					k.inherited = refValues{
						LocalDir:   SelectFirstNonEmpty(ref.inherited.LocalDir, k.LocalDir, childTask.ResolvedLocalDir()),
						RemoteDir:  SelectFirstNonEmpty(ref.inherited.RemoteDir, k.RemoteDir, childTask.RemoteDir),
						Shell:      SelectFirstNonEmpty(ref.inherited.Shell, k.Shell, childTask.Shell),
						Become:     firstBool(ref.inherited.Become, k.Become, childTask.Become),
						BecomeUser: SelectFirstNonEmpty(ref.inherited.BecomeUser, k.BecomeUser, childTask.BecomeUser),
						Envs:       MergeEnvs(ref.inherited.Envs, k.Envs, childTask.Envs),
					}
					k.LocalDir = ref.LocalDir
					k.RemoteDir = ref.RemoteDir
					k.Shell = ref.Shell
					k.Become = ref.Become
					k.BecomeUser = ref.BecomeUser
					k.Envs = ref.Envs
					k.context = childTask.context

					// TODO: May need to add IgnoreErrors here
					tnn.TaskRefs = append(tnn.TaskRefs, k)
				}

				dfsTask(task, &tnn, tm, cycles, cr)
			}
		}
	}

	tn.Visiting = false
}

type FoundCyclicTaskDependency struct {
	Cycles []TaskLink
}

func (c *FoundCyclicTaskDependency) Error() string {
	var msg string

	var errPrefix = text.FgRed.Sprintf("error")
	var ptrPrefix = text.FgBlue.Sprintf("-->")
	msg = fmt.Sprintf("%s: %s\n", errPrefix, "found direct or indirect circular dependency")
	for i := range c.Cycles {
		msg += fmt.Sprintf("  %s %s\n      %s\n", ptrPrefix, c.Cycles[i].A.ID, c.Cycles[i].B.ID)
	}

	return msg
}
