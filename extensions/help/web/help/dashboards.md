A dashboard is a page of panels. Each panel runs one query against a data source and draws the answer. Start from a template, or build your own.

## The list {#list}

**Dashboards** lists the dashboards you can open. Use **Filter dashboards** to narrow the list, **New dashboard** to start an empty one, and **Import a dashboard** to paste JSON that was exported elsewhere. The menu at the end of each row has the actions for that dashboard.

## Edit a dashboard {#editor}

Open a dashboard and choose **Edit**. Rename it, move panels by dragging the handle, resize them from the corner, and use **Add panel** to put a new one on the page.

In the panel editor choose a **Datasource**, pick a **Visualization** (search by name if the list is long), write the query and press **Run preview**. **Apply** puts the panel on the page. Nothing is stored until you press **Save**; **Unsaved changes** shows while there is something to save. The time range card at the top applies to every panel unless a panel turns on its own range.

If a panel says its visualization is blocked or not installed, the page banner names the extension and links to **Extensions**. An administrator can approve or install it there.

## Start from a template {#templates}

Under **Start from a template** the ready-made dashboards show what they need, for example Prometheus with the sample metrics. When the needed data source exists, **Use template** creates your own copy to edit. When it does not, the card says so; add the data source or install the sample data first (see [Sample data](help:sample-data)), then come back.

## Share a dashboard {#share}

Choose **Share** on a dashboard you own. The dialog lists **Who has access**: the owner, the people and groups you added, and **General access** for the whole workspace. Add a person or a group, then choose whether they can view or edit. **Remove** takes access away again.

Sharing a dashboard does not share its data. A person who can open the dashboard but cannot use a panel's data source sees that panel empty with a short reason. Give them access to the data source in [Data sources](help:datasources), or ask an administrator.

## Export and import {#export}

**Export** shows the dashboard as JSON and lets you download it. **Import a dashboard** on the list reads such a file. To move dashboards from Grafana or Splunk see [Migration](help:migrate#dashboards).
