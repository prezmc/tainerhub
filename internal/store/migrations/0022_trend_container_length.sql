-- Container names in trends are Docker names, at most 255 bytes. Points
-- with longer names could only come from a buggy or hostile agent: drop
-- them, then make the database refuse them too.
DELETE FROM trend_points WHERE octet_length(container) > 255;
ALTER TABLE trend_points
    ADD CONSTRAINT trend_points_container_length CHECK (octet_length(container) <= 255);
