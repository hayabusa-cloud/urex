// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package interest_test

import (
	"fmt"

	"code.hybscloud.com/urex/interest"
)

func ExampleReceiver() {
	view, err := interest.NewReceiver(1, 8)
	if err != nil {
		panic(err)
	}
	cut := interest.Position{Generation: 1, Revision: 12}
	err = view.Apply(interest.Event{
		Kind: interest.Enter, Position: cut, Key: 17, Observation: 1, Data: []byte("orchard"),
	})
	if err != nil {
		panic(err)
	}
	_, _, visible := view.Lookup(17)
	fmt.Println(visible)

	if err := view.Apply(interest.Event{Kind: interest.Checkpoint, Position: cut}); err != nil {
		panic(err)
	}
	observation, value, _ := view.Lookup(17)
	fmt.Println(view.Position().Revision, observation, string(value))
	// Output:
	// false
	// 12 1 orchard
}
