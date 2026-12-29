An alert rule watches one query and says when it is bad, for example when errors per minute stay above 5 for ten minutes. This page shows what is firing now and the rules behind it.

## Alerts {#alerts}

Each row is one alert: a rule, the labels of the series that went wrong, its state and since when. **Firing** means the condition is true and has been long enough to alert. **Waiting** means it is true but not yet for the whole waiting time. **No data** means the query returned nothing, and **Could not check** means it failed or was refused. By default only alerts that need attention are listed; choose Everything to see recently resolved ones too.

**Acknowledge** tells your team you are looking at it. It mutes nothing: people are still notified and the alert stays firing until the condition clears. **History** lists every change of state of the rule. Values and labels are shown only to a person who may query the data source.

**Since** shows the time the alert started to fire, then how long ago. When the rule waits before it fires ("for 5m"), the row also says when the condition began to hold. A row that names a service links to its Traces, Metrics and Logs. Above the table, **Changes around this time** lists deploy and release lines found in the logs shortly before the alert, so a change is seen without searching for it.

## Rules and groups {#rules}

Rules are checked in groups. A group has an interval, such as every minute, and runs as a service identity. A group can be running, paused, or waiting for approval. **Pause** needs a reason and an end time, and the group resumes by itself. Nobody is notified while it is paused.

## Create a rule {#new}

**New rule** asks for the group, a name, the data source and query, and when it is bad: which value (last, average, highest...), the limit, how long it must stay true, and the severity. A rule never names who is told: that is decided by the routing policy. Choose **Check rule** first. The server looks the rule over and nothing is saved and no query is run. Only then can you **Create rule**. A new rule waits for the approval of its group before it is ever checked, unless you save it as a draft.

Other pages can link here with a query already filled in: `/alerting/new?datasource=NAME&query=TEXT&name=TEXT`. Nothing is sent until you check and create.

## Why a group needs approval {#approve}

A group runs unattended, with the rights of a service identity, so a person must look at exactly what it will do before it runs: who it runs as, how often, and every query of its rules. If any of that changes later, the new version waits for approval while the approved one keeps running. Approval is done in Access, on the Approvals tab, by an administrator who is signed in: an access token cannot approve, and the server may ask for confirmation of identity again. This page links there ("Review and approve in Access"). It is kept out of this extension on purpose, so that the power to approve stays with the one extension that may change who can do what.

## Silences {#silences}

A silence mutes notifications for a limited time. The rule is still checked, the alert still shows here and its history is kept. A silence always has a reason of at least 3 characters and an end; the longest allowed depends on the security level. **See what it mutes** shows which rules it reaches before you save it. A silence that reaches many rules needs an alert administrator.

## What this extension may do {#rights}

Reading alerts needs the right to read alerts. Creating rules and acknowledging need the right to change them, and silences need their own right. When one is missing the matching buttons are not shown. The server still checks you personally on every action. The change list reads log lines, so it needs the right to read OpenSearch or ClickHouse data sources; without a logs source it is simply not shown. Which words mark a change (default: deploy, release, rollout, rollback, upgrade), and which log source and data source are read, are your own setting "changes.config" (words, source, datasource).
