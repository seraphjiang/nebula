A job is something Nebula does on a schedule, such as starting a workflow every night. This page shows each job, when it runs next and how its last runs went.

## The list {#list}

Each row is a job you can see: its state, how often it runs, when it runs next and how the last run went. The page refreshes by itself every half minute. A banner at the top appears when the clock that starts jobs is unhealthy; jobs are not lost, they start late or are caught up by their missed-run rule.

## Needs a person {#queue}

Jobs that will not run on their own are listed first with the reason: waiting for approval, expired, missing the code that runs them, or not taken by the clock. Choose **Review and approve** or open the job to see what to do.

## One job {#one}

The job page shows what it does, its schedule in words, who it runs as, its retry, overlap and missed-run rules, and its run history. **Run now** starts one run at once, using the stored version and parameters. A run in progress can be cancelled. For a workflow job the run links to the workflow run.

## Pause and resume {#pause}

**Pause** needs a reason and an end time (1 hour, 1 day, 1 week or your own). The job resumes by itself at the end time, and anyone with the right can resume it earlier. A longer pause is refused at stricter security levels.

## Approve a job {#approve}

A job runs only with an approved binding. **Review and approve** shows the exact job, its schedule and who it will run as. Approval is for that version only: if someone changes the job meanwhile, you are told and nothing is approved. Some security levels need a confirmation or a second person; where this server cannot ask for that yet, the page says so.
