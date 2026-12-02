// sdk/schema.go

package sdk

import "io/fs"

// Schema is what a feature tells the kernel about its database tables.
type Schema struct {
	// Migrations is the feature's folder of SQL files, named NNNN_name.sql,
	// usually an embed.FS. The kernel applies each file once, in name order.
	Migrations fs.FS
}
