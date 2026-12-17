package views

// Building is the value of a Browse section HolyArrs is still building: the upstream body said
// so. It is never cached (see Unkept), so the next request asks again.
type Building struct{}

// Unkept marks Building as never cached.
func (*Building) Unkept() {}
