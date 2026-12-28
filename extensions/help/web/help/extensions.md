Extensions add pages and panel types to Nebula. This page is for administrators: you decide which extensions are installed, which permissions they get and who can use them.

## Installed and Store {#install}

**Installed** lists what the workspace has, with its state and policy. **Store** lists what you can add. Choosing **Install** opens a dialog that names the extension, the permissions it asks for and its publisher. Nothing runs until you approve.

## Scan mode {#scan}

Before an extension is installed its files are scanned for risky code. The scan mode is a workspace setting and a notice at the top of **Installed** and **Store** shows it: in **enforce** mode a serious finding stops the install, in **warn** mode the findings are shown and you decide, in **off** mode nothing is scanned. The install dialog repeats what applies to the mode that is on. Change the mode under **Trust**.

## Policies {#policies}

Each installed extension has a policy: **blocked**, **opt-in** (people turn it on in My extensions), **default-on** or **required**. Other people only see what you approved.

## My extensions {#mine}

**My extensions** lists what your administrator approved for you. Turn on the ones you want; a page that an extension adds appears in the sidebar after the page reloads.

## Revocations, audit and trust {#trust}

**Revocations** lists versions that were withdrawn. **Audit log** records every install, approval and change. **Trust** holds the signing keys you accept and the scan mode.
