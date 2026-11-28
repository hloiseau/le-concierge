extends SceneTree

func _initialize() -> void:
	call_deferred("probe")

func probe() -> void:
	var scene = load("res://signaletique.tscn").instantiate()
	root.add_child(scene)
	for check in [[JOY_BUTTON_DPAD_RIGHT, 0, 1], [JOY_BUTTON_DPAD_LEFT, 1, 0]]:
		var event := InputEventJoypadButton.new()
		event.device = 0
		event.button_index = check[0]
		event.pressed = true
		var before: int = scene.variant_index
		root.push_input(event, true)
		print(event.as_text(), " : ", before, " -> ", scene.variant_index)
		if before != check[1] or scene.variant_index != check[2]:
			quit(1)
			return
	quit(0)
