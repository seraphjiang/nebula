Access shows who can do what in your workspace and lets an administrator change it. Only administrators see it in the menu, and the server checks every change again. Access needs people to sign in: on a server where sign-in is not turned on, the page says so and shows nothing to change.

## Who can do what {#matrix}

Each row is a person or a group. **By person** shows what each of them can do: see shared content, change it, query data, use the assistant, administer the workspace, let the assistant act without asking, and run workflows. A check mark means a role gives it. **By resource** flips the view: choose a kind of content or a data source and see who can do what with it.

Open a row to see why. The side panel lists every role behind each ability and where it came from: given here, set on the account, or through a group. Choose an **Access level** (Viewer, Member, Editor or Administrator) to change it in one step. You see what will change and any warnings before you press Apply.

The matrix shows what roles give. The owner of one item, and people it was shared with, can do more with that item; open the item and choose Share to see them.

## Groups {#groups}

A group gives the same roles to everyone in it. **Local** groups are made here: create one, add members, then give the group a role. **Identity provider** groups come from sign-in. They are read only, but you can give them a role. Deleting a group removes its members, its roles and every share that named it.

## Roles and templates {#roles}

A role is a set of abilities and the data sources it reaches. The four built-in roles cannot be changed. Choose **Use this template** to start a role of your own, then change anything before saving.

You can only give what you hold yourself. Roles that carry something you do not hold are disabled with the reason. The abilities **Let the assistant act without asking** and **Run workflows** are not implied by Administrator, so their controls appear only if you hold them.

## Service identities {#identities}

A service identity is an account for unattended work, such as a nightly report or a workflow that runs on a schedule. It cannot sign in, it owns nothing, and it can only do what you list: **read**, **query** and **run**, plus **write** for a workflow or CI, on the data sources you choose. It never gets administrator rights.

Choose **New service identity**, give it a name and a reason, choose what it may do and which data sources it may use, and check the summary. You can only give what you hold yourself. At higher security levels the server asks you to confirm your identity again first.

The identity is lent to a workflow or a scheduled job from that workflow or job, not from here. A workflow or job that is changed after it was approved stops until a person approves it again, and so does one whose approver lost the right to give the identity's access. **Where it is used** looks up what a workflow or job is bound to.

**Disable** stops everything that uses the identity at its next run, and you can enable it again. **Revoke for good** is final. Jobs and workflows never need a credential; **Issue a credential** is only for a caller outside Nebula, only when an operator allows it, and the secret is shown once.

Taking a role away always asks first and says what the person would lose. If you remove your own administrator role the page says so and, afterwards, tells you that you are no longer an administrator; another administrator can give it back. The credential of a service identity is shown once: Escape does not close it, and Copy puts it on the clipboard.

## Approvals {#approvals}

Alert rule groups run on their own, as a service identity, so a person has to approve them before any of their rules is checked. They wait on the **Approvals** tab: new groups, and groups whose identity, interval or queries changed after the last approval (the version approved before keeps running meanwhile). **Review and approve** shows who the group runs as, how often, what changed, and every query. Approval is for exactly what you see: if the group changes first, nothing is approved and you look again.

Only a person signed in to the web app can approve; an access token cannot, and the server may ask you to confirm your identity again. The Alerting page links here instead of approving itself, because approving is a decision about authority and only Access may take it. Jobs that wait for approval are approved on the Jobs page.

## Notifications {#notifications}

A **channel** is a place alerts and reports can be sent: a webhook, a Slack channel, or an email relay. **Add a channel** asks for a name, where it sends (a host for a webhook, an SMTP relay with port 465 or 587 for email, always over TLS; port 25 and plain text are refused), and the secret: the webhook address, or the mail login as user:password. The secret goes into the vault once and is never shown again; use **Replace secret** to change it. A new channel is checked, created, given its secret and approved in one go, and it sends nothing until the routing points at it.

**Send a test** sends a fixed message with no data and tells you whether it arrived, or why not (a host that cannot be found, a failed secure connection, a rejected login). Tests are limited to 5 an hour per person. **Turn off** stops a channel at once. A changed address, host or allowed domain sends the channel back to **Needs approval**.

**Recipients** (email channels) is the list of who the channel may mail: a domain (anyone at it), or one address for 30 days, 90 days or a year. **Add** and **Remove** change the list; a channel with none says **No recipients** and sends to nobody, which is also what the notice says when the last person on a list was removed. Changing the list sends the channel back to **Needs approval**.

**Where alerts go** shows the routing. Until one is saved nothing leaves Nebula and alerts only show on the Alerting page. **Change** picks the channel for every alert that no other route catches (and, for email, who gets it), shows how many current alerts would be sent somewhere else, and only then saves. Routes with conditions are shown; they are edited through the API for now.

## When the server says no {#refusals}

The message appears next to the control you used.

- **You cannot give access you do not have yourself**: ask someone who holds it, or choose a smaller role.
- **This would leave the workspace without an administrator**: make someone else an administrator first.
- **That person or group was not found**: only active people and existing groups can be added.
- **Access can only be changed from a signed-in session**: sign in to the web app; an API token cannot do this.
- **Confirm your identity again**: at this security level an administrator re-confirms before lending authority to unattended work.
- **You cannot give the identity something you do not hold yourself**: take that ability or data source off the list.
