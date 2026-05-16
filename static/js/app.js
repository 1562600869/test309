let currentRoom = null;
let isLecturer = true;
let eventSource = null;

let isDrawing = false;
let currentTool = 'pen';
let penColor = '#000000';
let penSize = 3;
let lastX = 0;
let lastY = 0;

let playbackData = null;
let isPlaying = false;
let playbackTimer = null;

document.addEventListener('DOMContentLoaded', () => {
    initEventSource();
    loadRooms();
    initEventListeners();
    initWhiteboard();
});

function initEventSource() {
    eventSource = new EventSource('/sse');
    
    eventSource.onmessage = (event) => {
        const data = JSON.parse(event.data);
        handleSSEMessage(data);
    };
    
    eventSource.onerror = () => {
        console.log('SSE error, reconnecting...');
    };
}

function handleSSEMessage(data) {
    switch (data.type) {
        case 'danmaku':
            addDanmakuToList(data.data, true);
            break;
        case 'pin_danmaku':
            pinDanmaku(data.data.danmaku_id);
            break;
        case 'delete_danmaku':
            removeDanmaku(data.data.danmaku_id);
            break;
        case 'question':
            addQuestionToList(data.data, true);
            break;
        case 'answer_question':
            markQuestionAnswered(data.data.question_id, data.data.answer);
            break;
        case 'check_in_start':
            startCheckInBanner(data.data.expire_time);
            break;
        case 'check_in_done':
            addCheckinToList(data.data, true);
            break;
        case 'whiteboard':
            handleWhiteboardAction(data.data);
            break;
        case 'room_status':
            updateRoomStatusUI(data.data.room_id, data.data.status);
            break;
    }
}

function initEventListeners() {
    document.getElementById('btn-lecturer').addEventListener('click', () => setRole(true));
    document.getElementById('btn-student').addEventListener('click', () => setRole(false));
    
    document.getElementById('btn-create-room').addEventListener('click', createRoom);
    document.getElementById('btn-start-live').addEventListener('click', () => updateRoomStatus('live'));
    document.getElementById('btn-end-live').addEventListener('click', () => updateRoomStatus('ended'));
    
    document.getElementById('btn-send-danmaku').addEventListener('click', sendDanmaku);
    document.getElementById('btn-ask-question').addEventListener('click', askQuestion);
    
    document.getElementById('btn-start-checkin').addEventListener('click', startCheckin);
    document.getElementById('btn-do-checkin').addEventListener('click', doCheckin);
    
    document.querySelectorAll('.tab-btn').forEach(btn => {
        btn.addEventListener('click', (e) => switchTab(e.target.dataset.tab));
    });
    
    document.querySelectorAll('.tool-btn').forEach(btn => {
        btn.addEventListener('click', (e) => {
            if (e.target.dataset.tool === 'clear') {
                clearWhiteboard();
            } else {
                setTool(e.target.dataset.tool);
            }
        });
    });
    
    document.getElementById('pen-color').addEventListener('change', (e) => {
        penColor = e.target.value;
    });
    
    document.getElementById('pen-size').addEventListener('change', (e) => {
        penSize = parseInt(e.target.value);
    });
    
    document.getElementById('btn-play-playback').addEventListener('click', startPlayback);
    document.getElementById('btn-pause-playback').addEventListener('click', pausePlayback);
}

function setRole(lecturer) {
    isLecturer = lecturer;
    document.getElementById('btn-lecturer').classList.toggle('active', lecturer);
    document.getElementById('btn-student').classList.toggle('active', !lecturer);
    document.querySelector('.create-room').style.display = lecturer ? 'block' : 'none';
    document.querySelector('.room-controls').style.display = lecturer ? 'flex' : 'none';
    document.querySelector('.whiteboard-toolbar').style.display = lecturer ? 'flex' : 'none';
}

async function loadRooms() {
    try {
        const response = await fetch('/api/rooms/list');
        const rooms = await response.json();
        const container = document.getElementById('rooms-container');
        container.innerHTML = '';
        
        rooms.forEach(room => {
            const div = document.createElement('div');
            div.className = 'room-item';
            div.dataset.id = room.id;
            div.innerHTML = `
                <h4>${room.title}</h4>
                <p>讲师: ${room.lecturer}</p>
                <p>开始时间: ${new Date(room.start_time).toLocaleString()}</p>
                <span class="status-badge status-${room.status}">
                    ${room.status === 'upcoming' ? '预告' : room.status === 'live' ? '直播中' : '已结束'}
                </span>
            `;
            div.addEventListener('click', () => selectRoom(room));
            container.appendChild(div);
        });
    } catch (error) {
        console.error('Failed to load rooms:', error);
    }
}

async function createRoom() {
    const title = document.getElementById('room-title').value;
    const lecturer = document.getElementById('lecturer-name').value;
    const startTime = document.getElementById('start-time').value;
    
    if (!title || !lecturer || !startTime) {
        alert('请填写完整信息');
        return;
    }
    
    try {
        const response = await fetch('/api/rooms', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({
                title,
                lecturer,
                start_time: startTime,
                cover: ''
            })
        });
        
        const room = await response.json();
        loadRooms();
        selectRoom(room);
    } catch (error) {
        console.error('Failed to create room:', error);
    }
}

function selectRoom(room) {
    currentRoom = room;
    
    document.querySelectorAll('.room-item').forEach(item => {
        item.classList.toggle('active', item.dataset.id == room.id);
    });
    
    document.getElementById('no-room-selected').classList.add('hidden');
    document.getElementById('room-content').classList.remove('hidden');
    document.getElementById('current-room-title').textContent = room.title;
    
    updateRoomStatusUI(room.id, room.status);
    loadRoomData(room.id);
    checkActiveCheckIn(room.id);
}

async function checkActiveCheckIn(roomId) {
    try {
        const response = await fetch(`/api/checkin/active/${roomId}`);
        if (response.ok) {
            const data = await response.json();
            startCheckInBanner(data.expire_time);
        }
    } catch (error) {
        console.error('No active check-in');
    }
}

function updateRoomStatusUI(roomId, status) {
    if (currentRoom && currentRoom.id == roomId) {
        currentRoom.status = status;
        const badge = document.getElementById('room-status');
        badge.className = `status-badge status-${status}`;
        badge.textContent = status === 'upcoming' ? '预告' : status === 'live' ? '直播中' : '已结束';
    }
    
    const roomItem = document.querySelector(`.room-item[data-id="${roomId}"]`);
    if (roomItem) {
        const badge = roomItem.querySelector('.status-badge');
        badge.className = `status-badge status-${status}`;
        badge.textContent = status === 'upcoming' ? '预告' : status === 'live' ? '直播中' : '已结束';
    }
}

async function updateRoomStatus(status) {
    if (!currentRoom) return;
    
    try {
        await fetch(`/api/rooms/status/${currentRoom.id}`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ status })
        });
    } catch (error) {
        console.error('Failed to update room status:', error);
    }
}

async function loadRoomData(roomId) {
    try {
        const [danmakus, questions, checkins] = await Promise.all([
            fetch(`/api/danmakus/${roomId}`).then(r => r.json()),
            fetch(`/api/questions/${roomId}`).then(r => r.json()),
            fetch(`/api/checkins/${roomId}`).then(r => r.json())
        ]);
        
        document.getElementById('danmakus-list').innerHTML = '';
        document.getElementById('questions-list').innerHTML = '';
        document.getElementById('checkins-list').innerHTML = '';
        
        danmakus.forEach(d => addDanmakuToList(d, false));
        questions.forEach(q => addQuestionToList(q, false));
        checkins.forEach(c => addCheckinToList(c, false));
    } catch (error) {
        console.error('Failed to load room data:', error);
    }
}

async function sendDanmaku() {
    const user = document.getElementById('danmaku-user').value || '匿名用户';
    const content = document.getElementById('danmaku-content').value;
    
    if (!content || !currentRoom) return;
    
    try {
        const response = await fetch('/api/danmakus', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({
                room_id: currentRoom.id,
                user,
                content
            })
        });
        
        if (response.status === 429) {
            alert('弹幕发送频率过高，请10秒后再试');
            return;
        }
        
        document.getElementById('danmaku-content').value = '';
    } catch (error) {
        console.error('Failed to send danmaku:', error);
    }
}

function addDanmakuToList(danmaku, prepend = false) {
    const list = document.getElementById('danmakus-list');
    const div = document.createElement('div');
    div.className = 'message-item';
    div.dataset.id = danmaku.id;
    
    const time = new Date(danmaku.timestamp).toLocaleTimeString();
    let actions = '';
    
    if (isLecturer) {
        actions = `
            <div class="message-actions">
                <button class="btn-pin" onclick="pinDanmaku(${danmaku.id})">置顶</button>
                <button class="btn-delete" onclick="deleteDanmaku(${danmaku.id})">删除</button>
            </div>
        `;
    }
    
    div.innerHTML = `
        <div>
            <span class="user">${danmaku.user}</span>
            <span class="time">${time}</span>
        </div>
        <div class="content">${danmaku.content}</div>
        ${actions}
    `;
    
    if (prepend) {
        list.insertBefore(div, list.firstChild);
    } else {
        list.appendChild(div);
    }
    
    if (danmaku.is_pinned) {
        document.getElementById('pinned-danmaku').classList.remove('hidden');
        document.getElementById('pinned-content').textContent = `${danmaku.user}: ${danmaku.content}`;
    }
}

async function pinDanmaku(danmakuId) {
    try {
        await fetch(`/api/danmakus/pin/${danmakuId}`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' }
        });
        
        const item = document.querySelector(`#danmakus-list .message-item[data-id="${danmakuId}"]`);
        if (item) {
            const content = item.querySelector('.content').textContent;
            const user = item.querySelector('.user').textContent;
            document.getElementById('pinned-danmaku').classList.remove('hidden');
            document.getElementById('pinned-content').textContent = `${user}: ${content}`;
        }
    } catch (error) {
        console.error('Failed to pin danmaku:', error);
    }
}

async function deleteDanmaku(danmakuId) {
    try {
        await fetch(`/api/danmakus/delete/${danmakuId}`, {
            method: 'DELETE',
            headers: { 'Content-Type': 'application/json' }
        });
    } catch (error) {
        console.error('Failed to delete danmaku:', error);
    }
}

function removeDanmaku(danmakuId) {
    const item = document.querySelector(`#danmakus-list .message-item[data-id="${danmakuId}"]`);
    if (item) item.remove();
}

async function askQuestion() {
    const user = document.getElementById('question-user').value || '匿名用户';
    const content = document.getElementById('question-content').value;
    
    if (!content || !currentRoom) return;
    
    try {
        await fetch('/api/questions', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({
                room_id: currentRoom.id,
                user,
                content
            })
        });
        document.getElementById('question-content').value = '';
    } catch (error) {
        console.error('Failed to ask question:', error);
    }
}

function addQuestionToList(question, prepend = false) {
    const list = document.getElementById('questions-list');
    const div = document.createElement('div');
    div.className = 'message-item';
    div.dataset.id = question.id;
    
    const time = new Date(question.timestamp).toLocaleTimeString();
    let actions = '';
    let answerHtml = '';
    
    if (question.is_answered) {
        answerHtml = `<div class="answer">回答: ${question.answer}</div>`;
    } else if (isLecturer) {
        actions = `
            <div class="message-actions">
                <button class="btn-answer" onclick="showAnswerForm(${question.id})">回答</button>
            </div>
            <div id="answer-form-${question.id}" class="answer-form hidden">
                <input type="text" placeholder="输入回答...">
                <button onclick="submitAnswer(${question.id})">提交</button>
            </div>
        `;
    }
    
    div.innerHTML = `
        <div>
            <span class="user">${question.user}</span>
            <span class="time">${time}</span>
            ${question.is_answered ? '<span style="color: #137333; font-weight: 500;">✓ 已回答</span>' : ''}
        </div>
        <div class="content">${question.content}</div>
        ${answerHtml}
        ${actions}
    `;
    
    if (prepend) {
        list.appendChild(div);
    } else {
        list.appendChild(div);
    }
}

function showAnswerForm(questionId) {
    document.getElementById(`answer-form-${questionId}`).classList.remove('hidden');
}

async function submitAnswer(questionId) {
    const form = document.getElementById(`answer-form-${questionId}`);
    const input = form.querySelector('input');
    const answer = input.value;
    
    if (!answer) return;
    
    try {
        await fetch(`/api/questions/answer/${questionId}`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ answer })
        });
    } catch (error) {
        console.error('Failed to submit answer:', error);
    }
}

function markQuestionAnswered(questionId, answer) {
    const item = document.querySelector(`#questions-list .message-item[data-id="${questionId}"]`);
    if (item) {
        const actions = item.querySelector('.message-actions');
        if (actions) actions.remove();
        
        const form = item.querySelector('.answer-form');
        if (form) form.remove();
        
        const answerDiv = document.createElement('div');
        answerDiv.className = 'answer';
        answerDiv.textContent = `回答: ${answer}`;
        item.appendChild(answerDiv);
    }
}

async function startCheckin() {
    if (!currentRoom) return;
    
    try {
        await fetch('/api/checkin/start', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ room_id: currentRoom.id })
        });
    } catch (error) {
        console.error('Failed to start checkin:', error);
    }
}

function startCheckInBanner(expireTime) {
    document.getElementById('checkin-banner').classList.remove('hidden');
    document.getElementById('btn-do-checkin').textContent = '立即签到';
    document.getElementById('btn-do-checkin').disabled = false;
    updateCheckInTimer(expireTime);
}

function updateCheckInTimer(expireTimeUnix) {
    const now = Math.floor(Date.now() / 1000);
    const remaining = Math.max(0, expireTimeUnix - now);
    document.getElementById('checkin-timer').textContent = remaining;
    
    if (remaining > 0) {
        setTimeout(() => updateCheckInTimer(expireTimeUnix), 1000);
    } else {
        document.getElementById('checkin-banner').classList.add('hidden');
    }
}

async function doCheckin() {
    const user = document.getElementById('danmaku-user').value || '匿名用户';
    
    if (!currentRoom) return;
    
    try {
        const response = await fetch('/api/checkin/do', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({
                room_id: currentRoom.id,
                user
            })
        });
        
        if (!response.ok) {
            const errorText = await response.text();
            alert(errorText || '签到失败');
            return;
        }
        
        document.getElementById('btn-do-checkin').textContent = '已签到';
        document.getElementById('btn-do-checkin').disabled = true;
    } catch (error) {
        alert('签到失败');
    }
}

function addCheckinToList(checkin, prepend = false) {
    const list = document.getElementById('checkins-list');
    const div = document.createElement('div');
    div.className = 'message-item';
    
    const time = new Date(checkin.timestamp).toLocaleTimeString();
    div.innerHTML = `
        <div>
            <span class="user">${checkin.user}</span>
            <span class="time">${time}</span>
        </div>
        <div class="content">✓ 已签到</div>
    `;
    
    if (prepend) {
        list.insertBefore(div, list.firstChild);
    } else {
        list.appendChild(div);
    }
}

function switchTab(tab) {
    document.querySelectorAll('.tab-btn').forEach(btn => {
        btn.classList.toggle('active', btn.dataset.tab === tab);
    });
    
    document.querySelectorAll('.tab-content').forEach(content => {
        content.classList.add('hidden');
    });
    
    document.getElementById(`tab-${tab}`).classList.remove('hidden');
}

function initWhiteboard() {
    const canvas = document.getElementById('whiteboard');
    const ctx = canvas.getContext('2d');
    
    canvas.addEventListener('mousedown', startDrawing);
    canvas.addEventListener('mousemove', draw);
    canvas.addEventListener('mouseup', stopDrawing);
    canvas.addEventListener('mouseout', stopDrawing);
}

function setTool(tool) {
    currentTool = tool;
    document.querySelectorAll('.tool-btn').forEach(btn => {
        btn.classList.toggle('active', btn.dataset.tool === tool);
    });
}

function getCanvasPos(e) {
    const canvas = document.getElementById('whiteboard');
    const rect = canvas.getBoundingClientRect();
    return {
        x: e.clientX - rect.left,
        y: e.clientY - rect.top
    };
}

function startDrawing(e) {
    if (!isLecturer || !currentRoom) return;
    
    isDrawing = true;
    const pos = getCanvasPos(e);
    lastX = pos.x;
    lastY = pos.y;
}

function draw(e) {
    if (!isDrawing || !isLecturer || !currentRoom) return;
    
    const canvas = document.getElementById('whiteboard');
    const ctx = canvas.getContext('2d');
    const pos = getCanvasPos(e);
    
    ctx.beginPath();
    ctx.moveTo(lastX, lastY);
    ctx.lineTo(pos.x, pos.y);
    ctx.strokeStyle = currentTool === 'eraser' ? '#ffffff' : penColor;
    ctx.lineWidth = currentTool === 'eraser' ? penSize * 3 : penSize;
    ctx.lineCap = 'round';
    ctx.stroke();
    
    sendWhiteboardAction('draw', {
        x1: lastX,
        y1: lastY,
        x2: pos.x,
        y2: pos.y,
        color: currentTool === 'eraser' ? '#ffffff' : penColor,
        size: currentTool === 'eraser' ? penSize * 3 : penSize
    });
    
    lastX = pos.x;
    lastY = pos.y;
}

function stopDrawing() {
    isDrawing = false;
}

async function sendWhiteboardAction(actionType, data) {
    if (!currentRoom) return;
    
    try {
        await fetch('/api/whiteboard', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({
                room_id: currentRoom.id,
                op_type: actionType,
                op_data: JSON.stringify(data)
            })
        });
    } catch (error) {
        console.error('Failed to send whiteboard action:', error);
    }
}

function handleWhiteboardAction(action) {
    const canvas = document.getElementById('whiteboard');
    const ctx = canvas.getContext('2d');
    const data = JSON.parse(action.op_data);
    
    if (action.op_type === 'draw') {
        ctx.beginPath();
        ctx.moveTo(data.x1, data.y1);
        ctx.lineTo(data.x2, data.y2);
        ctx.strokeStyle = data.color;
        ctx.lineWidth = data.size;
        ctx.lineCap = 'round';
        ctx.stroke();
    } else if (action.op_type === 'clear') {
        ctx.clearRect(0, 0, canvas.width, canvas.height);
    }
}

function clearWhiteboard() {
    const canvas = document.getElementById('whiteboard');
    const ctx = canvas.getContext('2d');
    ctx.clearRect(0, 0, canvas.width, canvas.height);
    sendWhiteboardAction('clear', {});
}

async function startPlayback() {
    if (!currentRoom) return;
    
    try {
        const response = await fetch(`/api/playback/${currentRoom.id}`);
        playbackData = await response.json();
        
        const canvas = document.getElementById('whiteboard');
        const ctx = canvas.getContext('2d');
        ctx.clearRect(0, 0, canvas.width, canvas.height);
        
        document.getElementById('danmakus-list').innerHTML = '';
        document.getElementById('questions-list').innerHTML = '';
        
        isPlaying = true;
        playNextEvent(0);
    } catch (error) {
        console.error('Failed to load playback data:', error);
    }
}

function pausePlayback() {
    isPlaying = false;
    if (playbackTimer) {
        clearTimeout(playbackTimer);
    }
}

function playNextEvent(index) {
    if (!isPlaying || !playbackData) return;
    
    const allEvents = [
        ...playbackData.danmakus.map(d => ({ ...d, type: 'danmaku' })),
        ...playbackData.questions.map(q => ({ ...q, type: 'question' })),
        ...playbackData.whiteboard.map(w => ({ ...w, type: 'whiteboard' }))
    ].sort((a, b) => new Date(a.timestamp) - new Date(b.timestamp));
    
    if (index >= allEvents.length) {
        document.getElementById('playback-progress').textContent = '100';
        return;
    }
    
    const event = allEvents[index];
    const progress = Math.round((index / allEvents.length) * 100);
    document.getElementById('playback-progress').textContent = progress;
    
    switch (event.type) {
        case 'danmaku':
            addDanmakuToList(event, true);
            break;
        case 'question':
            addQuestionToList(event, false);
            break;
        case 'whiteboard':
            handleWhiteboardAction(event);
            break;
    }
    
    playbackTimer = setTimeout(() => playNextEvent(index + 1), 500);
}
