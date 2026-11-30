ALTER TABLE cookie_sources ADD COLUMN description TEXT NOT NULL DEFAULT '';
UPDATE profiles SET description = note WHERE description = '' AND note != '';
ALTER TABLE profiles DROP COLUMN note;
