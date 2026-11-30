package addonapi

import "context"

// HAGet is the last state Home Assistant sent of one of the entities the add-on reads (attribute "" for
// its state), or of one attribute of it. Known is false while none has arrived. The ha.state events that
// say each change arrive on Events; HAStateOf reads one.
func (c *Client) HAGet(ctx context.Context, entity, attribute string) (HAState, error) {
	var st HAState
	err := c.Call(ctx, OpHAGet, HAGet{Entity: entity, Attribute: attribute}, &st)
	return st, err
}

// HACall asks Home Assistant to run one of the add-on's listed actions on entities it reads ("light.turn_on"
// on "light.example"), with data, and returns once Home Assistant has said it ran. A device whose Home
// Assistant does not let it perform actions answers unavailable.
func (c *Client) HACall(ctx context.Context, action string, entities []string, data map[string]any) error {
	return c.Call(ctx, OpHACall, HACall{Action: action, EntityID: entities, Data: data}, nil)
}
