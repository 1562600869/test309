package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

type LiveRoom struct {
	ID         int       `json:"id"`
	Title      string    `json:"title"`
	Lecturer   string    `json:"lecturer"`
	StartTime  time.Time `json:"start_time"`
	Cover      string    `json:"cover"`
	Status     string    `json:"status"`
	CreatedAt  time.Time `json:"created_at"`
}

type Danmaku struct {
	ID         int       `json:"id"`
	RoomID     int       `json:"room_id"`
	User       string    `json:"user"`
	Content    string    `json:"content"`
	IsPinned   bool      `json:"is_pinned"`
	Timestamp  time.Time `json:"timestamp"`
}

type Question struct {
	ID         int       `json:"id"`
	RoomID     int       `json:"room_id"`
	User       string    `json:"user"`
	Content    string    `json:"content"`
	Answer     string    `json:"answer"`
	IsAnswered bool      `json:"is_answered"`
	Timestamp  time.Time `json:"timestamp"`
}

type CheckIn struct {
	ID         int       `json:"id"`
	RoomID     int       `json:"room_id"`
	User       string    `json:"user"`
	Timestamp  time.Time `json:"timestamp"`
}

type WhiteboardOp struct {
	ID        int       `json:"id"`
	RoomID    int       `json:"room_id"`
	Timestamp time.Time `json:"timestamp"`
	OpType    string    `json:"op_type"`
	OpData    string    `json:"data"`
}

type CheckInSession struct {
	ID        int       `json:"id"`
	RoomID    int       `json:"room_id"`
	CreatedAt time.Time `json:"created_at"`
}

var (
	db                *sql.DB
	sseClients        = make(map[chan string]struct{})
	sseMutex          sync.RWMutex
	userDanmakuTimes  = make(map[string][]time.Time)
	danmakuRateMutex  sync.Mutex
)

const (
	danmakuRateWindow = 10 * time.Second
	maxDanmakuPerWindow = 5
	sseChannelCapacity = 50
	checkInDuration = 60 * time.Second
)

func initDB() {
	var err error
	db, err = sql.Open("sqlite3", "./live.db")
	if err != nil {
		log.Fatal(err)
	}

	createTables()
}

func createTables() {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS live_rooms (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			title TEXT NOT NULL,
			lecturer TEXT NOT NULL,
			start_time DATETIME NOT NULL,
			cover TEXT,
			status TEXT DEFAULT 'upcoming',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS danmakus (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			room_id INTEGER NOT NULL,
			user TEXT NOT NULL,
			content TEXT NOT NULL,
			is_pinned INTEGER DEFAULT 0,
			timestamp DATETIME DEFAULT CURRENT_TIMESTAMP,
			FOREIGN KEY (room_id) REFERENCES live_rooms(id)
		)`,
		`CREATE TABLE IF NOT EXISTS questions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			room_id INTEGER NOT NULL,
			user TEXT NOT NULL,
			content TEXT NOT NULL,
			answer TEXT,
			is_answered INTEGER DEFAULT 0,
			timestamp DATETIME DEFAULT CURRENT_TIMESTAMP,
			FOREIGN KEY (room_id) REFERENCES live_rooms(id)
		)`,
		`CREATE TABLE IF NOT EXISTS check_ins (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			room_id INTEGER NOT NULL,
			user TEXT NOT NULL,
			timestamp DATETIME DEFAULT CURRENT_TIMESTAMP,
			FOREIGN KEY (room_id) REFERENCES live_rooms(id)
		)`,
		`CREATE TABLE IF NOT EXISTS checkin_sessions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			room_id INTEGER NOT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			FOREIGN KEY (room_id) REFERENCES live_rooms(id)
		)`,
		`CREATE TABLE IF NOT EXISTS whiteboard_ops (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			room_id INTEGER NOT NULL,
			timestamp DATETIME DEFAULT CURRENT_TIMESTAMP,
			op_type TEXT NOT NULL,
			op_data TEXT NOT NULL,
			FOREIGN KEY (room_id) REFERENCES live_rooms(id)
		)`,
	}

	for _, stmt := range statements {
		_, err := db.Exec(stmt)
		if err != nil {
			log.Fatal(err)
		}
	}
}

func broadcastMessage(messageType string, data interface{}) {
	msg := map[string]interface{}{
		"type": messageType,
		"data": data,
	}
	msgBytes, _ := json.Marshal(msg)
	msgStr := string(msgBytes)

	sseMutex.RLock()
	defer sseMutex.RUnlock()
	for client := range sseClients {
		select {
		case client <- msgStr:
		default:
		}
	}
}

func sseHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("Access-Control-Allow-Origin", "*")

	clientChan := make(chan string, sseChannelCapacity)
	sseMutex.Lock()
	sseClients[clientChan] = struct{}{}
	sseMutex.Unlock()

	defer func() {
		sseMutex.Lock()
		delete(sseClients, clientChan)
		sseMutex.Unlock()
		close(clientChan)
	}()

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
		return
	}

	for {
		select {
		case msg := <-clientChan:
			fmt.Fprintf(w, "data: %s\n\n", msg)
			flusher.Flush()
		case <-r.Context().Done():
			return
		}
	}
}

func createRoomHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var room LiveRoom
	err := json.NewDecoder(r.Body).Decode(&room)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	result, err := db.Exec(`
		INSERT INTO live_rooms (title, lecturer, start_time, cover, status)
		VALUES (?, ?, ?, ?, 'upcoming')
	`, room.Title, room.Lecturer, room.StartTime, room.Cover)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	id, _ := result.LastInsertId()
	room.ID = int(id)
	room.Status = "upcoming"

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(room)
}

func getRoomsHandler(w http.ResponseWriter, r *http.Request) {
	rows, err := db.Query(`
		SELECT id, title, lecturer, start_time, cover, status, created_at
		FROM live_rooms ORDER BY created_at DESC
	`)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var rooms []LiveRoom
	for rows.Next() {
		var room LiveRoom
		err := rows.Scan(&room.ID, &room.Title, &room.Lecturer, &room.StartTime, &room.Cover, &room.Status, &room.CreatedAt)
		if err != nil {
			continue
		}
		rooms = append(rooms, room)
	}

	if rooms == nil {
		rooms = []LiveRoom{}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(rooms)
}

func updateRoomStatusHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	pathParts := strings.Split(r.URL.Path, "/")
	if len(pathParts) < 4 {
		http.Error(w, "Invalid path", http.StatusBadRequest)
		return
	}
	roomID, _ := strconv.Atoi(pathParts[3])

	var req struct {
		Status string `json:"status"`
	}
	json.NewDecoder(r.Body).Decode(&req)

	_, err := db.Exec(`UPDATE live_rooms SET status = ? WHERE id = ?`, req.Status, roomID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	broadcastMessage("room_status", map[string]interface{}{
		"room_id": roomID,
		"status":  req.Status,
	})

	w.WriteHeader(http.StatusOK)
}

func checkDanmakuRateLimit(user string) bool {
	danmakuRateMutex.Lock()
	defer danmakuRateMutex.Unlock()

	now := time.Now()
	cutoff := now.Add(-danmakuRateWindow)

	times, exists := userDanmakuTimes[user]
	if !exists {
		userDanmakuTimes[user] = []time.Time{now}
		return true
	}

	var validTimes []time.Time
	for _, t := range times {
		if t.After(cutoff) {
			validTimes = append(validTimes, t)
		}
	}

	if len(validTimes) >= maxDanmakuPerWindow {
		userDanmakuTimes[user] = validTimes
		return false
	}

	validTimes = append(validTimes, now)
	userDanmakuTimes[user] = validTimes
	return true
}

func sendDanmakuHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var danmaku Danmaku
	err := json.NewDecoder(r.Body).Decode(&danmaku)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if !checkDanmakuRateLimit(danmaku.User) {
		http.Error(w, "Rate limit exceeded: max 5 danmakus per 10 seconds", http.StatusTooManyRequests)
		return
	}

	result, err := db.Exec(`
		INSERT INTO danmakus (room_id, user, content, is_pinned)
		VALUES (?, ?, ?, 0)
	`, danmaku.RoomID, danmaku.User, danmaku.Content)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	id, _ := result.LastInsertId()
	danmaku.ID = int(id)
	danmaku.Timestamp = time.Now()
	danmaku.IsPinned = false

	broadcastMessage("danmaku", danmaku)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(danmaku)
}

func getDanmakusHandler(w http.ResponseWriter, r *http.Request) {
	pathParts := strings.Split(r.URL.Path, "/")
	if len(pathParts) < 4 {
		http.Error(w, "Invalid path", http.StatusBadRequest)
		return
	}
	roomID, _ := strconv.Atoi(pathParts[3])

	rows, err := db.Query(`
		SELECT id, room_id, user, content, is_pinned, timestamp
		FROM danmakus WHERE room_id = ? ORDER BY timestamp DESC
	`, roomID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var danmakus []Danmaku
	for rows.Next() {
		var d Danmaku
		err := rows.Scan(&d.ID, &d.RoomID, &d.User, &d.Content, &d.IsPinned, &d.Timestamp)
		if err != nil {
			continue
		}
		danmakus = append(danmakus, d)
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(danmakus)
}

func pinDanmakuHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	pathParts := strings.Split(r.URL.Path, "/")
	if len(pathParts) < 4 {
		http.Error(w, "Invalid path", http.StatusBadRequest)
		return
	}
	danmakuID, _ := strconv.Atoi(pathParts[3])

	_, err := db.Exec(`UPDATE danmakus SET is_pinned = 1 WHERE id = ?`, danmakuID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	broadcastMessage("pin_danmaku", map[string]interface{}{
		"danmaku_id": danmakuID,
	})

	w.WriteHeader(http.StatusOK)
}

func deleteDanmakuHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	pathParts := strings.Split(r.URL.Path, "/")
	if len(pathParts) < 4 {
		http.Error(w, "Invalid path", http.StatusBadRequest)
		return
	}
	danmakuID, _ := strconv.Atoi(pathParts[3])

	_, err := db.Exec(`DELETE FROM danmakus WHERE id = ?`, danmakuID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	broadcastMessage("delete_danmaku", map[string]interface{}{
		"danmaku_id": danmakuID,
	})

	w.WriteHeader(http.StatusOK)
}

func askQuestionHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var question Question
	err := json.NewDecoder(r.Body).Decode(&question)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	result, err := db.Exec(`
		INSERT INTO questions (room_id, user, content)
		VALUES (?, ?, ?)
	`, question.RoomID, question.User, question.Content)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	id, _ := result.LastInsertId()
	question.ID = int(id)
	question.Timestamp = time.Now()
	question.IsAnswered = false

	broadcastMessage("question", question)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(question)
}

func getQuestionsHandler(w http.ResponseWriter, r *http.Request) {
	pathParts := strings.Split(r.URL.Path, "/")
	if len(pathParts) < 4 {
		http.Error(w, "Invalid path", http.StatusBadRequest)
		return
	}
	roomID, _ := strconv.Atoi(pathParts[3])

	rows, err := db.Query(`
		SELECT id, room_id, user, content, answer, is_answered, timestamp
		FROM questions WHERE room_id = ? ORDER BY is_answered ASC, timestamp ASC
	`, roomID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var questions []Question
	for rows.Next() {
		var q Question
		err := rows.Scan(&q.ID, &q.RoomID, &q.User, &q.Content, &q.Answer, &q.IsAnswered, &q.Timestamp)
		if err != nil {
			continue
		}
		questions = append(questions, q)
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(questions)
}

func answerQuestionHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	pathParts := strings.Split(r.URL.Path, "/")
	if len(pathParts) < 4 {
		http.Error(w, "Invalid path", http.StatusBadRequest)
		return
	}
	questionID, _ := strconv.Atoi(pathParts[3])

	var req struct {
		Answer string `json:"answer"`
	}
	json.NewDecoder(r.Body).Decode(&req)

	_, err := db.Exec(`
		UPDATE questions SET answer = ?, is_answered = 1 WHERE id = ?
	`, req.Answer, questionID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	broadcastMessage("answer_question", map[string]interface{}{
		"question_id": questionID,
		"answer":      req.Answer,
	})

	w.WriteHeader(http.StatusOK)
}

func startCheckInHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		RoomID int `json:"room_id"`
	}
	json.NewDecoder(r.Body).Decode(&req)

	_, err := db.Exec(`
		INSERT INTO checkin_sessions (room_id, created_at) VALUES (?, ?)
	`, req.RoomID, time.Now())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	expireTime := time.Now().Add(checkInDuration)

	broadcastMessage("check_in_start", map[string]interface{}{
		"room_id":     req.RoomID,
		"expire_time": expireTime.Unix(),
	})

	w.WriteHeader(http.StatusOK)
}

func doCheckInHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var checkIn CheckIn
	err := json.NewDecoder(r.Body).Decode(&checkIn)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	var latestSession CheckInSession
	err = db.QueryRow(`
		SELECT id, room_id, created_at FROM checkin_sessions 
		WHERE room_id = ? ORDER BY created_at DESC LIMIT 1
	`, checkIn.RoomID).Scan(&latestSession.ID, &latestSession.RoomID, &latestSession.CreatedAt)

	if err != nil {
		http.Error(w, "No active check-in session", http.StatusBadRequest)
		return
	}

	expireTime := latestSession.CreatedAt.Add(checkInDuration)
	if time.Now().After(expireTime) {
		http.Error(w, "Check-in session expired", http.StatusBadRequest)
		return
	}

	var existingUser string
	err = db.QueryRow(`
		SELECT user FROM check_ins WHERE room_id = ? AND user = ?
	`, checkIn.RoomID, checkIn.User).Scan(&existingUser)

	if err == nil {
		http.Error(w, "Already checked in", http.StatusBadRequest)
		return
	}

	_, err = db.Exec(`
		INSERT INTO check_ins (room_id, user) VALUES (?, ?)
	`, checkIn.RoomID, checkIn.User)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	checkIn.Timestamp = time.Now()

	broadcastMessage("check_in_done", checkIn)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(checkIn)
}

func getCheckInsHandler(w http.ResponseWriter, r *http.Request) {
	pathParts := strings.Split(r.URL.Path, "/")
	if len(pathParts) < 4 {
		http.Error(w, "Invalid path", http.StatusBadRequest)
		return
	}
	roomID, _ := strconv.Atoi(pathParts[3])

	rows, err := db.Query(`
		SELECT id, room_id, user, timestamp
		FROM check_ins WHERE room_id = ? ORDER BY timestamp DESC
	`, roomID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var checkIns []CheckIn
	for rows.Next() {
		var c CheckIn
		err := rows.Scan(&c.ID, &c.RoomID, &c.User, &c.Timestamp)
		if err != nil {
			continue
		}
		checkIns = append(checkIns, c)
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(checkIns)
}

func getActiveCheckInHandler(w http.ResponseWriter, r *http.Request) {
	pathParts := strings.Split(r.URL.Path, "/")
	if len(pathParts) < 4 {
		http.Error(w, "Invalid path", http.StatusBadRequest)
		return
	}
	roomID, _ := strconv.Atoi(pathParts[3])

	var latestSession CheckInSession
	err := db.QueryRow(`
		SELECT id, room_id, created_at FROM checkin_sessions 
		WHERE room_id = ? ORDER BY created_at DESC LIMIT 1
	`, roomID).Scan(&latestSession.ID, &latestSession.RoomID, &latestSession.CreatedAt)

	if err != nil {
		http.Error(w, "No active check-in session", http.StatusNotFound)
		return
	}

	expireTime := latestSession.CreatedAt.Add(checkInDuration)
	if time.Now().After(expireTime) {
		http.Error(w, "Check-in session expired", http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"session_id":  latestSession.ID,
		"room_id":     latestSession.RoomID,
		"expire_time": expireTime.Unix(),
	})
}

func whiteboardActionHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var action WhiteboardOp
	err := json.NewDecoder(r.Body).Decode(&action)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	result, err := db.Exec(`
		INSERT INTO whiteboard_ops (room_id, op_type, op_data)
		VALUES (?, ?, ?)
	`, action.RoomID, action.OpType, action.OpData)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	id, _ := result.LastInsertId()
	action.ID = int(id)
	action.Timestamp = time.Now()

	broadcastMessage("whiteboard", action)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(action)
}

func getWhiteboardActionsHandler(w http.ResponseWriter, r *http.Request) {
	pathParts := strings.Split(r.URL.Path, "/")
	if len(pathParts) < 4 {
		http.Error(w, "Invalid path", http.StatusBadRequest)
		return
	}
	roomID, _ := strconv.Atoi(pathParts[3])

	rows, err := db.Query(`
		SELECT id, room_id, timestamp, op_type, op_data
		FROM whiteboard_ops WHERE room_id = ? ORDER BY timestamp ASC
	`, roomID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var actions []WhiteboardOp
	for rows.Next() {
		var a WhiteboardOp
		err := rows.Scan(&a.ID, &a.RoomID, &a.Timestamp, &a.OpType, &a.OpData)
		if err != nil {
			continue
		}
		actions = append(actions, a)
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(actions)
}

func getPlaybackDataHandler(w http.ResponseWriter, r *http.Request) {
	pathParts := strings.Split(r.URL.Path, "/")
	if len(pathParts) < 4 {
		http.Error(w, "Invalid path", http.StatusBadRequest)
		return
	}
	roomID, _ := strconv.Atoi(pathParts[3])

	danmakus, _ := getDanmakusForRoom(roomID)
	questions, _ := getQuestionsForRoom(roomID)
	whiteboard, _ := getWhiteboardForRoom(roomID)

	data := map[string]interface{}{
		"danmakus":   danmakus,
		"questions":  questions,
		"whiteboard": whiteboard,
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(data)
}

func getDanmakusForRoom(roomID int) ([]Danmaku, error) {
	rows, err := db.Query(`
		SELECT id, room_id, user, content, is_pinned, timestamp
		FROM danmakus WHERE room_id = ? ORDER BY timestamp ASC
	`, roomID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var danmakus []Danmaku
	for rows.Next() {
		var d Danmaku
		err := rows.Scan(&d.ID, &d.RoomID, &d.User, &d.Content, &d.IsPinned, &d.Timestamp)
		if err != nil {
			continue
		}
		danmakus = append(danmakus, d)
	}
	return danmakus, nil
}

func getQuestionsForRoom(roomID int) ([]Question, error) {
	rows, err := db.Query(`
		SELECT id, room_id, user, content, answer, is_answered, timestamp
		FROM questions WHERE room_id = ? ORDER BY timestamp ASC
	`, roomID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var questions []Question
	for rows.Next() {
		var q Question
		err := rows.Scan(&q.ID, &q.RoomID, &q.User, &q.Content, &q.Answer, &q.IsAnswered, &q.Timestamp)
		if err != nil {
			continue
		}
		questions = append(questions, q)
	}
	return questions, nil
}

func getWhiteboardForRoom(roomID int) ([]WhiteboardOp, error) {
	rows, err := db.Query(`
		SELECT id, room_id, timestamp, op_type, op_data
		FROM whiteboard_ops WHERE room_id = ? ORDER BY timestamp ASC
	`, roomID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var actions []WhiteboardOp
	for rows.Next() {
		var a WhiteboardOp
		err := rows.Scan(&a.ID, &a.RoomID, &a.Timestamp, &a.OpType, &a.OpData)
		if err != nil {
			continue
		}
		actions = append(actions, a)
	}
	return actions, nil
}

func corsMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusOK)
			return
		}

		next(w, r)
	}
}

func main() {
	initDB()
	defer db.Close()

	fs := http.FileServer(http.Dir("./static"))
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.ServeFile(w, r, "./static/index.html")
			return
		}
		fs.ServeHTTP(w, r)
	})

	http.HandleFunc("/sse", corsMiddleware(sseHandler))
	http.HandleFunc("/api/rooms", corsMiddleware(createRoomHandler))
	http.HandleFunc("/api/rooms/list", corsMiddleware(getRoomsHandler))
	http.HandleFunc("/api/rooms/status/", corsMiddleware(updateRoomStatusHandler))
	http.HandleFunc("/api/danmakus", corsMiddleware(sendDanmakuHandler))
	http.HandleFunc("/api/danmakus/", corsMiddleware(getDanmakusHandler))
	http.HandleFunc("/api/danmakus/pin/", corsMiddleware(pinDanmakuHandler))
	http.HandleFunc("/api/danmakus/delete/", corsMiddleware(deleteDanmakuHandler))
	http.HandleFunc("/api/questions", corsMiddleware(askQuestionHandler))
	http.HandleFunc("/api/questions/", corsMiddleware(getQuestionsHandler))
	http.HandleFunc("/api/questions/answer/", corsMiddleware(answerQuestionHandler))
	http.HandleFunc("/api/checkin/start", corsMiddleware(startCheckInHandler))
	http.HandleFunc("/api/checkin/do", corsMiddleware(doCheckInHandler))
	http.HandleFunc("/api/checkin/", corsMiddleware(getCheckInsHandler))
	http.HandleFunc("/api/checkin/active/", corsMiddleware(getActiveCheckInHandler))
	http.HandleFunc("/api/whiteboard", corsMiddleware(whiteboardActionHandler))
	http.HandleFunc("/api/whiteboard/", corsMiddleware(getWhiteboardActionsHandler))
	http.HandleFunc("/api/playback/", corsMiddleware(getPlaybackDataHandler))

	log.Println("Server starting on :8080...")
	log.Fatal(http.ListenAndServe(":8080", nil))
}
