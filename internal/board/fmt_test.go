package board_test

import "fmt"

func formatV(v any) string    { return fmt.Sprintf("%v", v) }
func formatPlus(v any) string { return fmt.Sprintf("%+v %#v", v, v) }
