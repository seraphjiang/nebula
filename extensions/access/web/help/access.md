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

## When the server says no {#refusals}

The message appears next to the control you used.

- **You cannot give access you do not have yourself**: ask someone who holds it, or choose a smaller role.
- **This would leave the workspace without an administrator**: make someone else an administrator first.
- **That person or group was not found**: only active people and existing groups can be added.
- **Access can only be changed from a signed-in session**: sign in to the web app; an API token cannot do this.
