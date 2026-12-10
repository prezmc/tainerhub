-- Host network throughput in trends: bytes per second received (net_rx)
-- and sent (net_tx) over the host's physical interfaces, averaged over the
-- period, with the period's peaks. Host points only; NULL for containers,
-- older agents and agents that can't see the host's network.
ALTER TABLE trend_points
    ADD COLUMN net_rx     bigint,
    ADD COLUMN net_rx_max bigint,
    ADD COLUMN net_tx     bigint,
    ADD COLUMN net_tx_max bigint;
