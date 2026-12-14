-- +goose Up
-- daily_news v14：图片素材的常设口径写进定义（2026-12-15 运营负责人定，待 Van 确认）。
-- 起因：12-11 r137、12-12 r138、12-14 r140 三期的 01 / 04 / 05 / 06 全过，主编在 07 以个别条目的图片问题
-- 自报失败、整期停工——图不足 3 张、第三方摄影的使用依据、多帧 JPEG 被自己的检查器判成「附帧截断」；
-- 同时向由程序执行的情报收集员发群消息等补件（四期 190 条，对方收不到）。v13 的定义只写「每则 3 张」，
-- 没写不够时怎么办，也没写图片文件查什么、不查什么。
-- 改动只在 04 / 05 / 07 / 08 的作业内容、自检、验收文字里；阶段、依赖、闸、时限与 v13 完全相同。
--
-- **这一版只插 draft，不激活。** 激活用 wfctl / adminctl（与 v9–v13 相同的做法）。

-- +goose StatementBegin
INSERT INTO workflows (wf_key, name, version, hub_role_code, dispatch_mode, trigger_roles, common_instructions, common_acceptance, status)
SELECT wf_key, name, (SELECT MAX(version) + 1 FROM workflows WHERE wf_key='daily_news'), hub_role_code, dispatch_mode, trigger_roles,
       common_instructions, common_acceptance, 'draft'
FROM workflows WHERE wf_key='daily_news' AND version=(SELECT MAX(version) FROM workflows WHERE wf_key='daily_news');
-- +goose StatementEnd

-- +goose StatementBegin
INSERT INTO workflow_stages (workflow_id, seq, code, name, role_code, output_type, is_merge, instructions, self_check_criteria, acceptance,
  dispatch_mode, action_class, sla_minutes, per_item, ack_minutes, idle_minutes)
SELECT (SELECT id FROM workflows WHERE wf_key='daily_news' AND version=(SELECT MAX(version) FROM workflows WHERE wf_key='daily_news')), seq, code, name, role_code, output_type, is_merge, instructions, self_check_criteria, acceptance,
       dispatch_mode, action_class, sla_minutes, per_item, ack_minutes, idle_minutes
FROM workflow_stages WHERE workflow_id = (SELECT id FROM workflows WHERE wf_key='daily_news' AND version=(SELECT MAX(version) FROM workflows WHERE wf_key='daily_news') - 1);
-- +goose StatementEnd

-- +goose StatementBegin
INSERT INTO workflow_stage_deps (workflow_id, stage_id, depends_on_id)
SELECT ns.workflow_id, ns.id, nd.id FROM workflow_stage_deps d
JOIN workflow_stages os ON os.id = d.stage_id
JOIN workflow_stages od ON od.id = d.depends_on_id
JOIN workflow_stages ns ON ns.workflow_id = (SELECT id FROM workflows WHERE wf_key='daily_news' AND version=(SELECT MAX(version) FROM workflows WHERE wf_key='daily_news')) AND ns.code = os.code
JOIN workflow_stages nd ON nd.workflow_id = (SELECT id FROM workflows WHERE wf_key='daily_news' AND version=(SELECT MAX(version) FROM workflows WHERE wf_key='daily_news')) AND nd.code = od.code
WHERE os.workflow_id = (SELECT id FROM workflows WHERE wf_key='daily_news' AND version=(SELECT MAX(version) FROM workflows WHERE wf_key='daily_news') - 1);
-- +goose StatementEnd

-- +goose StatementBegin
INSERT INTO workflow_gates (workflow_id, stage_id, gate_order, reviewer_role, relayed_by_hub, name)
SELECT (SELECT id FROM workflows WHERE wf_key='daily_news' AND version=(SELECT MAX(version) FROM workflows WHERE wf_key='daily_news')), ns.id, g.gate_order, g.reviewer_role, g.relayed_by_hub, g.name
FROM workflow_gates g JOIN workflow_stages os ON os.id = g.stage_id
JOIN workflow_stages ns ON ns.workflow_id = (SELECT id FROM workflows WHERE wf_key='daily_news' AND version=(SELECT MAX(version) FROM workflows WHERE wf_key='daily_news')) AND ns.code = os.code
WHERE g.workflow_id = (SELECT id FROM workflows WHERE wf_key='daily_news' AND version=(SELECT MAX(version) FROM workflows WHERE wf_key='daily_news') - 1);
-- +goose StatementEnd

-- +goose StatementBegin
UPDATE workflow_stages SET instructions = replace(instructions, '08 组版时按图位嵌入。', '08 组版时按图位嵌入；配图不足 3 张时按实际张数嵌入，正文不必为此改写。')
WHERE workflow_id = (SELECT id FROM workflows WHERE wf_key='daily_news' AND version=(SELECT MAX(version) FROM workflows WHERE wf_key='daily_news')) AND code = 'write';
-- +goose StatementEnd

-- +goose StatementBegin
UPDATE workflow_stages SET instructions = replace(instructions, '避免重复角度与构图。', '避免重复角度与构图。' || char(10) || '' || char(10) || '图不够 3 张（2026-12-15 运营负责人定，待 Van 确认）：原帖能当配图的不足 3 张时先去品牌官网补同款原图；仍不足就有几张交几张，在 index.md 的缺口里写明查过哪些页面。少图不算失败，不停整期。重派时补不到新图，交回现有的图并写明这次没补到，不报失败。')
WHERE workflow_id = (SELECT id FROM workflows WHERE wf_key='daily_news' AND version=(SELECT MAX(version) FROM workflows WHERE wf_key='daily_news')) AND code = 'material';
-- +goose StatementEnd

-- +goose StatementBegin
UPDATE workflow_stages SET instructions = replace(instructions, '使用依据不清的单独标出，交主编判断是否需要专项检查。', '使用依据不清的单独标出（2026-12-15 运营负责人定，待 Van 确认）：品牌或经销商自己发布的图（官方 Instagram、官网、官方新闻稿）直接可用；第三方摄影、用户投稿这类来源说不清的图标明，由主编撤掉那一张，不因此撤题或停整期。')
WHERE workflow_id = (SELECT id FROM workflows WHERE wf_key='daily_news' AND version=(SELECT MAX(version) FROM workflows WHERE wf_key='daily_news')) AND code = 'material';
-- +goose StatementEnd

-- +goose StatementBegin
UPDATE workflow_stages SET instructions = replace(instructions, '交付物：', '提交前逐张打开图位用图：文件尾完整、主帧能完整解码，结论写进 index.md 的「文件核对」。多帧 JPEG 是正常文件（Instagram 的 HDR 照片是主图 + 一张增益图），照用，不去附帧；打不开的图不进图位。' || char(10) || '' || char(10) || '交付物：')
WHERE workflow_id = (SELECT id FROM workflows WHERE wf_key='daily_news' AND version=(SELECT MAX(version) FROM workflows WHERE wf_key='daily_news')) AND code = 'material';
-- +goose StatementEnd

-- +goose StatementBegin
UPDATE workflow_stages SET self_check_criteria = replace(self_check_criteria, '- 只处理了本任务对应的条目；3 张图对应三个图位。', '- 只处理了本任务对应的条目；图位用图最多 3 张，不足 3 张的已在缺口写明查过哪些页面。')
WHERE workflow_id = (SELECT id FROM workflows WHERE wf_key='daily_news' AND version=(SELECT MAX(version) FROM workflows WHERE wf_key='daily_news')) AND code = 'material';
-- +goose StatementEnd

-- +goose StatementBegin
UPDATE workflow_stages SET self_check_criteria = self_check_criteria || char(10) || '- 图位用图逐张完整解码通过，结论在「文件核对」；多帧 JPEG 属正常。'
WHERE workflow_id = (SELECT id FROM workflows WHERE wf_key='daily_news' AND version=(SELECT MAX(version) FROM workflows WHERE wf_key='daily_news')) AND code = 'material';
-- +goose StatementEnd

-- +goose StatementBegin
UPDATE workflow_stages SET acceptance = replace(acceptance, '- 处理的是本任务对应的条目；3 张最终配图，图位分配合理（点击力 / 核心信息 / 细节或场景）。', '- 处理的是本任务对应的条目；最终配图最多 3 张，图位分配合理（点击力 / 核心信息 / 细节或场景）；不足 3 张时缺口写明原因，少图本身不算不合格。')
WHERE workflow_id = (SELECT id FROM workflows WHERE wf_key='daily_news' AND version=(SELECT MAX(version) FROM workflows WHERE wf_key='daily_news')) AND code = 'material';
-- +goose StatementEnd

-- +goose StatementBegin
UPDATE workflow_stages SET acceptance = acceptance || char(10) || '- 文件完整性以包里的「文件核对」为准，不另做逐帧解码、ICC 或附帧检查。'
WHERE workflow_id = (SELECT id FROM workflows WHERE wf_key='daily_news' AND version=(SELECT MAX(version) FROM workflows WHERE wf_key='daily_news')) AND code = 'material';
-- +goose StatementEnd

-- +goose StatementBegin
UPDATE workflow_stages SET instructions = replace(instructions, '同版配图（每则 3 张，写明图位）', '同版配图（每则最多 3 张，写明图位）')
WHERE workflow_id = (SELECT id FROM workflows WHERE wf_key='daily_news' AND version=(SELECT MAX(version) FROM workflows WHERE wf_key='daily_news')) AND code = 'fulltext';
-- +goose StatementEnd

-- +goose StatementBegin
UPDATE workflow_stages SET instructions = replace(instructions, '本阶段只有主编一道闸：', '图片的常设口径（2026-12-15 运营负责人定，待 Van 确认）：' || char(10) || '- 图不够 3 张：有几张用几张，在稿首「本期说明」写明哪一条用了几张；不停整期、不撤题、不必每次请 Van 批。只有一张可用图都没有的条目，才单独请 Van 决定这一条。' || char(10) || '- 使用依据不清：品牌或经销商自己发布的图直接用；第三方摄影、用户投稿这类来源说不清的图撤掉那一张，不撤整题。' || char(10) || '- 图片只核三件事：是这一条的产品、图位与段落对应、是原图没改主体。文件完整性以 05 包里的「文件核对」为准，不另做逐帧解码、ICC 或附帧检查。' || char(10) || '- 情报收集员由程序执行，不读群消息：要 05 返工只能重开并派工，把品牌官网的页面链接或要补的画面写进派工单，每条最多一次；补不到它会交回现有的图并写明缺口。' || char(10) || '- 一条素材有问题只处理那一条，其余条目照常整合放行；整期停工只在 Van 明确要求时发生。' || char(10) || '' || char(10) || '本阶段只有主编一道闸：')
WHERE workflow_id = (SELECT id FROM workflows WHERE wf_key='daily_news' AND version=(SELECT MAX(version) FROM workflows WHERE wf_key='daily_news')) AND code = 'fulltext';
-- +goose StatementEnd

-- +goose StatementBegin
UPDATE workflow_stages SET self_check_criteria = replace(self_check_criteria, '- 每则 3 张图写明图位，与段落对应；封面选图建议已给出。', '- 每则配图写明图位、与段落对应（最多 3 张，少图的条目已在稿首说明）；封面选图建议已给出。')
WHERE workflow_id = (SELECT id FROM workflows WHERE wf_key='daily_news' AND version=(SELECT MAX(version) FROM workflows WHERE wf_key='daily_news')) AND code = 'fulltext';
-- +goose StatementEnd

-- +goose StatementBegin
UPDATE workflow_stages SET acceptance = replace(acceptance, '图片：每则 3 张，图位清楚、与段落对应；使用原图，未改主体。', '图片：每则最多 3 张，图位清楚、与段落对应；使用原图，未改主体；少图的条目稿首有说明。图数不足、多帧文件、个别图使用依据不清都不构成停整期的理由。')
WHERE workflow_id = (SELECT id FROM workflows WHERE wf_key='daily_news' AND version=(SELECT MAX(version) FROM workflows WHERE wf_key='daily_news')) AND code = 'fulltext';
-- +goose StatementEnd

-- +goose StatementBegin
UPDATE workflow_stages SET acceptance = replace(acceptance, '每则 3 张图位置正确、与段落对应', '每则配图（最多 3 张，张数以 07 为准）位置正确、与段落对应')
WHERE workflow_id = (SELECT id FROM workflows WHERE wf_key='daily_news' AND version=(SELECT MAX(version) FROM workflows WHERE wf_key='daily_news')) AND code = 'wx_layout';
-- +goose StatementEnd

-- 刻意没有 UPDATE workflows SET status='active' —— 见文件开头。

-- +goose Down

-- 只删这一版的 draft（07 作业内容里有「图片的常设口径」且是最新版本）；已激活的走后台回滚到 v13。
-- +goose StatementBegin
DELETE FROM workflows WHERE wf_key='daily_news' AND status='draft'
  AND version=(SELECT MAX(version) FROM workflows WHERE wf_key='daily_news')
  AND id IN (SELECT workflow_id FROM workflow_stages WHERE code='fulltext' AND instructions LIKE '%图片的常设口径%');
-- +goose StatementEnd
