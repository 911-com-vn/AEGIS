-- F16-Δ10: the node that holds a work item's clone. Later stages go there.
CREATE TABLE IF NOT EXISTS work_item_nodes (
    work_item_id TEXT PRIMARY KEY REFERENCES work_items(id) ON DELETE CASCADE,
    node_id      TEXT NOT NULL,
    bound_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
