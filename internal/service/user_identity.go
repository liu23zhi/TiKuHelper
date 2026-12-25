package service

import "gorm.io/gorm"

// LookupUsernamesWithDB resolves numeric owners to login names for
// administrator-only views. It reads the users table directly so historical
// rows remain readable after the account is archived, and returns an empty map
// for deployments where the users table is not available.
func LookupUsernamesWithDB(db *gorm.DB, userIDs []int32) (map[int32]string, error) {
	return loadUsernamesWithDB(db, userIDs)
}
