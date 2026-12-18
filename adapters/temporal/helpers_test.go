package temporal

import "go.temporal.io/sdk/activity"

func registerName(n string) activity.RegisterOptions { return activity.RegisterOptions{Name: n} }
