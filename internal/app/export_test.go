package app

// bootPassesDone is closed once every one-off boot pass Build started has returned.
func (a *Application) bootPassesDone() <-chan struct{} {
	done := make(chan struct{})
	go func() {
		a.lifecycle.bootPasses.Wait()
		close(done)
	}()
	return done
}
