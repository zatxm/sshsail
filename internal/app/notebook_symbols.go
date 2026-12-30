package app

import (
	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

const notebookSymbols = "•€£¥©®™±≠≤≥÷×∞µαβπΩΣ°Δ☺♥₹" +
	"¿¡—…ÀÁÂÃÄÅÆÇÈÉÊËÌÍÎÏÑÒÓÔÕÖÙÚÛÜß" +
	"àáâãäåæçèéêëìíîïñòóôõöùúûüÿĞğİıŒœŞşŸ"

var notebookEmojiGroups = [...]struct {
	icon          rune
	label, glyphs string
}{
	{'😊', "笑脸和人物", "😀😃😄😁😆😅😂🤣😊🙂🙃😉😍🥰😘😗😙😚😋😛😜🤪😝🤑🤗🤭🤫🤔🤐🤨😐😑😶😏😒🙄😬🤥😌😔😪🤤😴😷🤒🤕🤢🤮🤧🥵🥶🥴😵🤯🤠🥳😎🤓🧐😕😟🙁😮😯😲😳🥺😦😧😨😰😥😢😭😱😖😣😞😓😩😫🥱😤😡😠🤬😈👿💀💩🤡👻👽🤖👋👏🙌🙏🤝👍👎💪👶👦👧👩👨🧑👮👷"},
	{'🐸', "动物和自然", "🐶🐱🐭🐹🐰🦊🐻🐼🐨🐯🦁🐮🐷🐸🐵🙈🙉🙊🐔🐧🐦🐤🦆🦉🐝🦋🐌🐞🐢🐍🦖🐙🐠🐬🐳🦈🐘🦒🦓🐿🌵🌲🌳🌴🌱🌿🍀🍁🍂🍃🌷🌹🌺🌻🌼🌸🌞🌙🌈🌧❄"},
	{'☕', "食物和饮料", "🍎🍐🍊🍋🍌🍉🍇🍓🫐🍒🍑🥭🍍🥝🍅🥑🍆🥕🌽🥔🍞🥐🧀🍳🥓🍔🍟🍕🌭🌮🍜🍝🍣🍱🍙🍚🍦🍩🍪🎂🍰🍫🍿☕🍵🥤🍺🍷"},
	{'🚢', "旅行和地点", "🚗🚕🚌🚎🏎🚓🚑🚒🚚🚲🛵🚂🚄🚇🚉✈🚀🛸🚁🚢⛵🛶🏠🏡🏢🏥🏫🏨🏪🏛🏯🏰🗼🗽⛰🌋🗻🏕🏖🏝🌃🌉"},
	{'⚽', "活动", "⚽🏀🏈⚾🎾🏐🏉🎱🏓🏸🥊🎯🎮🕹🎲♟🧩🎳⛳🎿🏂🏄🏊🚴🏃🎵🎶🎤🎸🎹🥁🎻🎬🎨🎭🏆🏅🎉🎊🎈🎁"},
	{'💡', "物品", "💡🔦🕯📱💻⌨🖥🖱🖨📷📸📹📺📻🎧☎📞🔋🔌💾💿🔍🔎📚📖📒📓📔📕📗📘📙📝✏🖊📌📍📎📁📂📅📆🔒🔓🔑🧰🔧🔨⚙⏰🕰⌚💎💰💳"},
	{'🔣', "特殊标记", "🔣ℹ⚠🚫⛔✅❌❗❓‼🔔🔕🔇🔊🔗🔖💬💭💤💯💢💥✨⭐🌟⚡🔥🔴🟠🟡🟢🔵🟣🟤⚫⚪🟥🟧🟨🟩🟦🟪🤍🖤💙💚💛💜🧡💔"},
	{'🏁', "旗帜", "🏁🚩🎌🏴🏳"},
}

func (c *notebookCanvas) openCharacterPicker(anchor *ui.Element, at notebookCaret, emoji bool) {
	a := c.host
	if b := c.block(at.item); b == nil || b.Text != at.text || b.Asset != "" {
		c.message(a.tr("请先在内容块内选择插入位置"))
		return
	}
	choose := func(value string) {
		c.closePopup()
		for w := range c.visibleWidgets {
			if w.id == at.item && w.editor != nil && w.editor.Text() == at.text && w.accessID != 0 {
				a.view.Event(fego.Event{Kind: fego.AccessAction, AccessID: w.accessID, Action: "focus"})
				if w.editor.ContainsFocus() {
					a.view.Event(fego.Event{Kind: fego.TextEdit, Start: at.start, End: at.end, Text: value})
				}
				return
			}
		}
	}
	grid := func(characters string) *ui.Element {
		var cells []*ui.Element
		for _, r := range characters {
			value := string(r)
			cell := ui.Box(c.characterGlyph(r, emoji)).Center().Height(28).Radius(4).
				Label(value).OnClick(func() { choose(value) })
			cells = append(cells, cell)
		}
		return ui.ScrollView(ui.Grid(10, cells...).Gap(2).FillWidth()).Fill()
	}
	title := "符号"
	var rows []*ui.Element
	var body *ui.Element
	if emoji {
		title = "表情符号"
		body = ui.Box(grid(notebookEmojiGroups[0].glyphs)).Grow(1).Fill()
		var buttons []*ui.Element
		for i, group := range notebookEmojiGroups {
			label := a.tr(group.label)
			button := ui.Box(c.characterGlyph(group.icon, true)).Center().Height(30).Radius(5).
				Label(label).Tooltip(label).OnClick(func() {
				for j, button := range buttons {
					button.Background(c.categoryFill(j == i))
				}
				body.Children(grid(group.glyphs))
			})
			button.Background(c.categoryFill(i == 0))
			buttons = append(buttons, button)
		}
		rows = append(rows, ui.Grid(len(buttons), buttons...).Gap(2).FillWidth())
	} else {
		body = grid(notebookSymbols).Grow(1)
	}
	header := ui.Row(ui.Text(a.tr(title)).Bold().Grow(1),
		sizedIconButton("close", a.tr("关闭"), 14, c.closePopup).Size(24, 24)).FillWidth()
	content := append([]*ui.Element{header}, rows...)
	content = append(content, body)
	card := ui.Card(ui.Column(content...).Gap(6).Fill()).Padding(8).Clip()
	c.openPopup(notebookPopup{anchor: anchor, card: card, width: 318, height: 314})
}

func (c *notebookCanvas) categoryFill(selected bool) ui.Color {
	if selected {
		return c.host.cfg.colorTheme().Raised
	}
	return ui.Color{}
}

func (c *notebookCanvas) characterGlyph(r rune, emoji bool) *ui.Element {
	if emoji {
		if glyph := c.emojiGlyph(r); glyph != nil {
			return ui.Image(glyph).Size(20, 20)
		}
	}
	return ui.Text(string(r)).FontSize(17)
}
