Workflows chain steps together: ask a data source a question, reshape the rows, save them, then refresh a dashboard. A workflow is stored as a definition you can edit here as a form or as text, and every run is recorded so you can see how it went.

## The list {#list}

Each row is a workflow you can see, with how its last run went. **Run** opens the Run tab, **Edit** opens the editor. Choose **New workflow** to start one.

## Edit a workflow {#editor}

The **Steps** tab lists the steps in order. Choose a step to edit it on the right, move it earlier or later, or delete it (you are asked first). There are fifteen kinds: query, reshape rows, write, refresh a visualization, a metric or a dashboard, render a report, run another workflow, call an extension action, group in order, run side by side, repeat for each item, decide, wait, and stop with a message.

**Parameters** are the values a person gives when they start a run. Use one in a step as `${params.name}`. A text parameter used inside query text must list the values it may take, so nobody can change the shape of a query by typing something clever. Numbers and yes/no values need no list.

**Settings** holds the title, who the workflow runs as, the longest it may run and how it can be started. The **JSON** tab shows the same definition as text; press Apply to bring your edits into the form.

As you type, the server checks the definition and lists what to fix in plain words. Hover a message for its rule code. Saving is off until the list is empty. If someone else saved first, you are told and nothing is overwritten.

## Run it {#run}

Fill in the parameters and press **Run now**. The run starts at once and its page updates while it works: each step shows its status, tries and time. **Show output** reads what a step produced; secrets and personal values are hidden in what is stored. **Cancel run** stops it at the next step and asks first.

## Run history {#history}

**Runs** lists every run you may see, newest first, with its result, start, duration and who started it. A person who can only run the workflow sees their own runs.

## Who can run it {#who}

Running a workflow needs its own permission, **Can run it**. Editing or administering a workflow does not give it, and it can only go to named people and groups, never to everyone. Someone with share access can give or take it away here; giving it replaces other access that person had to this workflow.

A workflow can run as the person who starts it, as its creator through a stored approval, or as a service identity. A stored approval is for runs with nobody present. A signed-in person approves it once; it ends on a date and stops working when the steps, who it runs as, the triggers or the parameters change, until someone approves it again. Approving and taking back need a signed-in session, not an access token.
