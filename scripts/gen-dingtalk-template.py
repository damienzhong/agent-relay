# -*- coding: utf-8 -*-
"""Generates assets/dingtalk/agentrelay-card.json, the AgentRelay card
template for the DingTalk card platform (assets/dingtalk/agentrelay-card.md).

It starts from the official approval template export, an ordinary message
card (type im, extendType NORMAL) with a title, a colored tag and buttons
that call back, keeps its component formats and replaces the content with
AgentRelay's variables. The title and the state are components of the card
body, not the card header, so they show whatever header the platform gives.

Usage: python3 scripts/gen-dingtalk-template.py <examples dir>
where <examples dir> is examples/ of
https://github.com/open-dingtalk/dingtalk-card-examples."""
import copy
import json
import os
import sys

ex = sys.argv[1]
out = os.path.join(os.path.dirname(os.path.abspath(__file__)), '..', 'assets', 'dingtalk', 'agentrelay-card.json')


def load(name):
    d = json.load(open(os.path.join(ex, name, name + '.json'), encoding='utf-8'))
    return d, json.loads(d['editorData'])


base, ed = load('审批模板')
_, chain_ed = load('事件链配置演示')

root = ed['schema']['componentsTree'][0]
kids = root['children']
by_id = {}


def index(n):
    by_id[n['id']] = n
    for c in n.get('children') or []:
        index(c)


index(root)
top_grid = kids[0]                          # [image | title | tag]
title_text = copy.deepcopy(by_id['node_ocl9s7wvur7'])
tag = copy.deepcopy(by_id['node_ocl9s7wvur8'])
title_col = copy.deepcopy(by_id['node_ocl9s7wvur4'])
tag_col = copy.deepcopy(by_id['node_ocl9s7wvur5'])
small_text = copy.deepcopy(by_id['node_ocl9s7wvur9'])   # gray, small
button_list = copy.deepcopy([c for c in kids if c['componentName'] == 'ButtonList'][0])


def first(n, name):
    if n['componentName'] == name:
        return n
    for c in n.get('children') or []:
        r = first(c, name)
        if r:
            return r


chain_root = chain_ed['schema']['componentsTree'][0]
markdown = copy.deepcopy(first(chain_root, 'Markdown'))
divider = copy.deepcopy(first(chain_root, 'Divider'))


def fixed():
    return {"type": "dynamicVisible", "value": True, "valueType": "fixed", "condition": {"op": "and", "conditions": []}}


def when(var, op, value=""):
    return {"type": "dynamicVisible", "value": True, "valueType": "condition", "condition": {"op": "and", "conditions": [
        {"value": value, "op": op, "variable": var, "variableType": "global", "type": "variable", "valueType": "fixed",
         "valueVariableType": "global"}]}}


def text(s):
    return {"i18n": False, "type": "dynamicString", "content": s}


# Head row: the title (bold) and the state tag, its color a variable.
title_text['id'] = 'node_ar_title'
title_text['props'].update(text=text('${title}'), bold=True, visible=fixed())
title_col['id'] = 'node_ar_title_col'
title_col['children'] = [title_text]
tag['id'] = 'node_ar_tag'
tag['props'].update(text=text('${tag}'), visible=when('tag', 'isNotEmpty'),
                    color={"type": "dynamicSelect", "valueType": "variable", "value": "blue", "variable": "tag_color",
                           "variableType": "global"})
tag_col['id'] = 'node_ar_tag_col'
tag_col['props']['visible'] = when('tag', 'isNotEmpty')
tag_col['children'] = [tag]
head = copy.deepcopy(top_grid)
head['id'] = 'node_ar_head'
head['children'] = [title_col, tag_col]

markdown['id'] = 'node_ar_body'
markdown['props'].update(visible=when('body', 'isNotEmpty'),
                         content={"type": "dynamicMarkdown", "valueType": "variable", "value": "", "variable": "body",
                                  "variableType": "global"})
divider['id'] = 'node_ar_divider'
divider['props']['visible'] = when('footer', 'isNotEmpty')
footer = small_text
footer['id'] = 'node_ar_footer'
footer['props'].update(text=text('${footer}'), visible=when('footer', 'isNotEmpty'))

# Buttons: one horizontal list; each of the two slots has a primary (blue),
# a normal (gray) and a disabled variant, shown by btn<n>_state. Enabled
# ones call back with the fixed param slot = n.
tpl = button_list['props']['buttons']['list'][0]
buttons = []
for slot in (1, 2):
    for state, color, status, action in (("primary", "blue", "normal", "request"), ("normal", "gray", "normal", "request"),
                                          ("disabled", "gray", "disabled", "url")):
        b = copy.deepcopy(tpl)
        b['id'] = f"btn{slot}_{state}"
        b['text'] = text('${btn%d_text}' % slot)
        b['status'], b['color'], b['actionType'] = status, color, action
        b['params'] = [{"type": "fixed", "variable": "", "value": str(slot), "name": "slot", "variableType": "global", "id": "1"}]
        b['visible'] = when(f"btn{slot}_state", "equal", state)
        if 'successToast' in b:
            b['successToast'] = text('')
        if 'failureToast' in b:
            b['failureToast'] = text('没有生效，稍后再点一次')
        if 'successCondition' in b:
            b['successCondition'] = {"op": "and", "conditions": []}
        buttons.append(b)
button_list['id'] = 'node_ar_buttons'
button_list['props']['buttons']['list'] = buttons
button_list['props']['visible'] = when('btn1_text', 'isNotEmpty')

root['children'] = [head, markdown, divider, footer, button_list]
root['props']['summaryContent'] = {"variable": "title", "variableType": "global", "type": "variableValue"}

names = [("title", "string", "卡片标题，也是会话列表里的摘要"), ("tag", "string", "状态标签的文字，空时不显示"),
         ("tag_color", "string", "状态标签的颜色：blue、green、orange、red、gray"),
         ("status", "string", "卡片状态（AgentRelay 内部用，不显示）"), ("body", "markdown", "正文"),
         ("footer", "string", "小字，空时连分隔线一起不显示"),
         ("btn1_text", "string", "按钮 1 的文字，空时整行按钮不显示"), ("btn1_state", "string", "按钮 1：primary、normal、disabled"),
         ("btn2_text", "string", "按钮 2 的文字，空时不显示"), ("btn2_state", "string", "按钮 2：primary、normal、disabled")]
ed['variableList'] = [{"name": n, "private": False, "type": t, "id": n, "description": d, "editorVarType": "variables"}
                      for n, t, d in names]
for k in ('expList', 'localList', 'formList'):
    ed[k] = []
ed['mockData'] = {"cardData": {"title": "等你确认：推送分支", "tag": "待确认", "tag_color": "orange", "status": "ask",
                               "body": "**#15 想做：**把分支 ar/15/fix 推到 origin\n\n同意后，这一轮里其他需要确认的动作也会直接做。",
                               "footer": "#15 · 30 分钟内没回就当不同意（14:36 前）",
                               "btn1_text": "同意", "btn1_state": "primary", "btn2_text": "不同意", "btn2_state": "normal"},
                  "cardPrivateData": {}, "localData": {}}
used = {'Card', 'Grid', 'BaseText', 'Tag', 'Markdown', 'Divider', 'ButtonList'}
maps = {m['componentName']: m for m in ed['schema']['componentsMap'] + chain_ed['schema']['componentsMap']}
ed['schema']['componentsMap'] = [maps[n] for n in maps if n in used]
ed['extension']['fileTypeList'][0]['fileSource'] = '{}'

result = {"editorData": json.dumps(ed, ensure_ascii=False), "widgetInfo": base['widgetInfo'], "type": base['type'],
          "mode": base['mode']}
json.dump(result, open(out, 'w', encoding='utf-8'), ensure_ascii=False)
print('wrote', os.path.normpath(out), os.path.getsize(out), 'bytes,', len(buttons), 'buttons,', base['type'],
      ed['extension'].get('extendType'))
