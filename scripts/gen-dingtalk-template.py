# -*- coding: utf-8 -*-
"""Generates assets/dingtalk/agentrelay-card.json from the official
helloworld export (open-dingtalk/dingtalk-card-examples), keeping its
component formats and replacing the content with AgentRelay's contract
(assets/dingtalk/agentrelay-card.md).

Usage: python3 scripts/gen-dingtalk-template.py <helloworld.json>
where helloworld.json is examples/helloworld/helloworld.json of
https://github.com/open-dingtalk/dingtalk-card-examples."""
import copy, json, os, sys

src = sys.argv[1]
out = os.path.join(os.path.dirname(os.path.abspath(__file__)), '..', 'assets', 'dingtalk', 'agentrelay-card.json')

base = json.load(open(src, encoding='utf-8'))
ed = json.loads(base['editorData'])
root = ed['schema']['componentsTree'][0]
kids = {c['componentName']: c for c in root['children']}
md_tpl, div_tpl, btnblock_tpl = kids['Markdown'], kids['DividerBlock'], kids['ButtonBlock']
btn_tpl = (json.loads(btnblock_tpl['props']['buttons']) if isinstance(btnblock_tpl['props']['buttons'], str)
           else btnblock_tpl['props']['buttons'])[0]

def visible_fixed():
    return {"type": "dynamicVisible", "value": True, "valueType": "fixed", "condition": {"op": "and", "conditions": []}}

def visible_when(var, op, value=""):
    return {"type": "dynamicVisible", "value": True, "valueType": "condition", "condition": {"op": "and", "conditions": [
        {"value": value, "op": op, "variable": var, "variableType": "global", "type": "variable", "valueType": "fixed",
         "valueVariableType": "global"}]}}

def like(tpl, prop):
    """Keeps the template's encoding of a prop: a JSON string or an object."""
    return isinstance(tpl['props'].get(prop), str)

def put(node, prop, value):
    node['props'][prop] = json.dumps(value, ensure_ascii=False) if like(node, prop) else value

# Header: the title, and the state as a colored tag.
put(root, 'cardName', {"i18n": False, "type": "dynamicString", "content": "${title}"})
put(root, 'tagText', {"i18n": False, "type": "dynamicString", "content": "${tag}"})
put(root, 'tagColor', {"type": "dynamicSelect", "valueType": "variable", "value": "blue", "variable": "tag_color", "variableType": "global"})

def markdown(node_id, var, top, cond=None):
    n = copy.deepcopy(md_tpl)
    n['id'] = node_id
    put(n, 'content', {"type": "dynamicMarkdown", "valueType": "variable", "value": "", "variable": var, "variableType": "global"})
    put(n, 'marginTop', top) if 'marginTop' in n['props'] else None
    put(n, 'visible', cond or visible_fixed())
    return n

body = markdown('node_ar_body', 'body', 12)
divider = copy.deepcopy(div_tpl)
divider['id'] = 'node_ar_divider'
put(divider, 'visible', visible_when('footer', 'isNotEmpty'))
footer = markdown('node_ar_footer', 'footer', 8, visible_when('footer', 'isNotEmpty'))

# Buttons: two slots, each drawn in one of three styles by btn<n>_state.
# Enabled ones call back with the fixed param slot = n; a disabled one
# does nothing (like helloworld's 已提交).
buttons = []
key = 0
for slot in (1, 2):
    for state, color, status, action in (("primary", "blue", "normal", "request"), ("normal", "gray", "normal", "request"),
                                          ("disabled", "gray", "disabled", "url")):
        b = copy.deepcopy(btn_tpl)
        b['$$key'] = str(key)
        key += 1
        b['id'] = f"btn{slot}_{state}"
        b['text'] = {"i18n": False, "type": "dynamicString", "content": "${btn%d_text}" % slot}
        b['status'] = status
        b['color'] = color
        b['actionType'] = action
        b['params'] = [{"type": "fixed", "variable": "", "value": str(slot), "name": "slot", "variableType": "global", "id": "1"}]
        b['successToast'] = {"i18n": False, "type": "dynamicString", "content": ""}
        b['failureToast'] = {"i18n": False, "type": "dynamicString", "content": "没有生效，稍后再点一次"}
        b['successCondition'] = {"op": "and", "conditions": []}
        b['visible'] = visible_when(f"btn{slot}_state", "equal", state)
        buttons.append(b)
btnblock = copy.deepcopy(btnblock_tpl)
btnblock['id'] = 'node_ar_buttons'
btnblock['props']['buttons'] = json.dumps(buttons, ensure_ascii=False) if like(btnblock_tpl, 'buttons') else buttons

root['children'] = [body, divider, footer, btnblock]

names = {"title": "卡片标题", "tag": "状态标签的文字", "tag_color": "状态标签的颜色：blue、green、orange、red、gray",
         "status": "卡片状态（AgentRelay 内部用，模板不显示）", "body": "正文", "footer": "小字",
         "btn1_text": "按钮 1 的文字，空时不显示", "btn1_state": "按钮 1：primary、normal、disabled",
         "btn2_text": "按钮 2 的文字，空时不显示", "btn2_state": "按钮 2：primary、normal、disabled"}
ed['variableList'] = [{"name": n, "private": False, "type": "markdown" if n in ("body", "footer") else "string", "id": n,
                       "description": d, "editorVarType": "variables"} for n, d in names.items()]
ed['expList'], ed['localList'], ed['formList'] = [], [], []
ed['mockData'] = {"cardData": {"title": "等你确认：推送分支", "tag": "待确认", "tag_color": "orange", "status": "ask",
                               "body": "**#15 想做：**把分支 ar/15/fix 推到 origin\n\n同意后，这一轮里其他需要确认的动作也会直接做。",
                               "footer": "#15 · 30 分钟内没回就当不同意（14:36 前）",
                               "btn1_text": "同意", "btn1_state": "primary", "btn2_text": "不同意", "btn2_state": "normal"},
                  "cardPrivateData": {}, "localData": {}}
ed['schema']['componentsMap'] = [m for m in ed['schema']['componentsMap']
                                 if m['componentName'] in ('Markdown', 'DividerBlock', 'ButtonBlock', 'StdCard')]
ed['extension']['fileTypeList'][0]['fileSource'] = '{}'

result = {"editorData": json.dumps(ed, ensure_ascii=False), "widgetInfo": base['widgetInfo'], "type": base['type'], "mode": base['mode']}
os.makedirs(os.path.dirname(out), exist_ok=True)
json.dump(result, open(out, 'w', encoding='utf-8'), ensure_ascii=False)
print('wrote', out, os.path.getsize(out), 'bytes;', len(buttons), 'buttons')
