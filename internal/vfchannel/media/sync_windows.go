package media

// Windows has no portable directory fsync. Production durability is Linux;
// Windows tests validate file contents and ordering only.
func syncDir(string) error { return nil }
