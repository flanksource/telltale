package github

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Permissions are the names that an App can be registered with, as GitHub documents
// them. It has a few that it does not document.
func Permissions() []string { return slices.Sorted(maps.Keys(permissionLevels)) }

// PermissionLevels are those of a permission, or nil if GitHub does not document it.
func PermissionLevels(name string) []string { return slices.Clone(permissionLevels[name]) }

// CheckPermissions refuses a level that a permission does not have, and gives the
// names that GitHub does not document.
func CheckPermissions(permissions map[string]string) (unknown []string, err error) {
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(permissions)) {
		levels, known := permissionLevels[name]
		switch {
		case slices.Contains([]string{"read", "write", "admin"}, name):
			errs = append(errs, fmt.Errorf("%s is what an App may do with a permission, and not one itself", name))
		case !known:
			unknown = append(unknown, name)
		case !slices.Contains(levels, permissions[name]):
			errs = append(errs, fmt.Errorf("the permission %s can be %s, not %s", name, strings.Join(levels, " or "), permissions[name]))
		}
	}
	return unknown, errors.Join(errs...)
}
