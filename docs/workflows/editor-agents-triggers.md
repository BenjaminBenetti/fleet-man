# Agents and triggers from the workflow editor

The desktop GUI's workflow editor (`fleet gui`) can add the agents a workflow
needs, and set the triggers that start it, without leaving the graph. Both use
the same forms and rules as the **Automation** panel.

## A new agent

**New agent** opens the agent form in a dialog over the editor. The form has
the same fields and checks as in Automation: name, command (the fleet's default
is offered), system prompt, and where it runs. It is in these places:

- **New agent** in the palette on the left;
- **+ Stage**, the **a** key, and a right-click on the canvas: **New agent…**
  under the agents. With no agents yet, **+ Stage** opens the form directly;
- a stage's **Run by** field and its menu: **New agent…**;
- the command palette (**Ctrl+Shift+P**, *fleet* · **New agent…**) while the
  editor is the active panel.

Only **Add agent** adds the agent. **Cancel**, **Escape** and the close button
add nothing, and the form starts empty next time. If the daemon refuses the
agent, for example because its name is taken, the dialog stays open with the
reason and what you typed. Graph keys do nothing while the dialog is open.

The editor stays as it was: the same tab, graph, selection, unsaved changes,
undo history and view. Once added, the agent is in the palette and in every
**Run by** list. Opened from **+ Stage**, the new agent runs the stage being
added. Opened from **Run by**, it runs that stage.

## The workflow's triggers

The **Triggers** section at the top of the inspector lists every trigger that
starts this workflow: its name, type, schedule or webhook, whether it is enabled
or paused, and how many there are. With none, it says so.

- **Assign** lists the fleet's other triggers, with what each starts now. A
  trigger starts either one workflow or agents, never several workflows.
  Assigning one asks first, saying what it will no longer start. The trigger
  keeps its type, schedule, filter, script, prompt, enabled state and name.
- **New** opens the trigger form in a dialog, already set to start this
  workflow. Its schedule and filter are checked as you type, and the whole
  trigger again before it is added. A refused trigger stays in the dialog with
  its reason.
- A stored or new trigger's **⋯** menu edits it in the same form. Fleet keeps no trigger that
  starts nothing, so a trigger cannot just be taken off. To stop it starting
  this workflow, edit it and choose what it starts instead, or delete it in
  Automation.

### Saved with the workflow

Assigned and new triggers show as **pending**, with what an assigned trigger
starts until then. **Save** saves them with the workflow in one change to the
fleet's settings. Either everything is saved or nothing is. Until then nothing
changes in the fleet, so:

- a new workflow can get its triggers before it has a name. Save asks for the
  name, then saves the workflow and its triggers together;
- a trigger never starts a workflow that is not saved, or a graph other than
  the one you save. Nothing is saved for you: unsaved edits stay unsaved until
  you press **Save**;
- **Remove** (new) or **Don't assign it** (assigned) in a pending trigger's
  **⋯** menu drops it. Closing the editor without saving drops them all, after
  asking.

Another window or client may change a trigger while it is pending here. If it
is deleted, or now starts something else than what you agreed to replace, the
row says so and **Save** saves nothing: not the graph, not any trigger. Your
graph and pending changes stay. **Assign it again…** asks again, showing what
the trigger starts now. Other changes to the trigger in the meantime, such as a
new schedule, are kept: only what it starts is changed. A stored trigger's
**Edit…** saves as you type, as in Automation.
