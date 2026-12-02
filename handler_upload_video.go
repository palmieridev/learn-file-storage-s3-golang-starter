package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"os/exec"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/bootdotdev/learn-file-storage-s3-golang-starter/internal/auth"

	"github.com/google/uuid"
)

func (cfg *apiConfig) handlerUploadVideo(w http.ResponseWriter, r *http.Request) {
	const maxBytes = 1 << 30
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)

	videoIDString := r.PathValue("videoID")
	videoID, err := uuid.Parse(videoIDString)
	if err != nil {
		respondWithError(w, http.StatusBadRequest, "Invalid ID", err)
		return
	}

	token, err := auth.GetBearerToken(r.Header)
	if err != nil {
		respondWithError(w, http.StatusUnauthorized, "Couldn't find JWT", err)
		return
	}

	userID, err := auth.ValidateJWT(token, cfg.jwtSecret)
	if err != nil {
		respondWithError(w, http.StatusUnauthorized, "Couldn't validate JWT", err)
		return
	}

	video, err := cfg.db.GetVideo(videoID)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Unable to retreive the data", err)
		return
	}
	if userID != video.UserID {
		respondWithError(w, http.StatusUnauthorized, "Not allowed", nil)
		return
	}

	fmt.Println("uploading video file for video", videoID, "by user", userID)

	videoFile, header, err := r.FormFile("video")
	if err != nil {
		log.Fatal("Couldn't receive the video:", err)
	}
	defer videoFile.Close()
	contentType := header.Header.Get("Content-Type")
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		log.Print(err)
	}

	if mediaType != "video/mp4" {
		respondWithError(w, http.StatusForbidden, "File format not supported", nil)
		return
	}

	newFile, err := os.CreateTemp("", "tubely-upload.mp4")
	if err != nil {
		log.Fatal(err)
	}
	defer os.Remove(newFile.Name())
	defer newFile.Close()

	_, err = io.Copy(newFile, videoFile)
	if err != nil {
		log.Fatal(err)
	}

	_, err = newFile.Seek(0, io.SeekStart)
	if err != nil {
		log.Fatal(err)
	}

	aspect, err := getVideoAspectRatio(newFile.Name())
	if err != nil {
		log.Fatal(err)
	}

	key := make([]byte, 32)
	rand.Read(key)
	var fileName string
	if aspect == "16:9" {
		fileName = "landscape/" + base64.RawURLEncoding.EncodeToString(key) + ".mp4"
	}
	if aspect == "9:16" {
		fileName = "portrait/" + base64.RawURLEncoding.EncodeToString(key) + ".mp4"
	}
	if aspect == "other" {
		fileName = "other/" + base64.RawURLEncoding.EncodeToString(key) + ".mp4"
	}
	s3File := s3.PutObjectInput{
		Bucket:      &cfg.s3Bucket,
		Key:         &fileName,
		Body:        newFile,
		ContentType: &mediaType,
	}
	_, err = cfg.s3Client.PutObject(context.Background(), &s3File)
	if err != nil {
		log.Fatal(err)
	}

	s3URL := fmt.Sprintf("https://%s.s3.%s.amazonaws.com/%s", cfg.s3Bucket, cfg.s3Region, fileName)
	video.VideoURL = &s3URL
	err = cfg.db.UpdateVideo(video)
	if err != nil {
		respondWithError(w, http.StatusInternalServerError, "Unable to update the video", err)
		return
	}

	respondWithJSON(w, http.StatusOK, video)
}

func getVideoAspectRatio(filePath string) (string, error) {
	cmd := exec.Command("ffprobe", "-v", "error", "-print_format", "json", "-show_streams", filePath)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	err := cmd.Run()
	if err != nil {
		return "", err
	}

	type aspectRatio struct {
		Streams []struct {
			Width  int `json:"width"`
			Height int `json:"height"`
		} `json:"streams"`
	}
	var aspects aspectRatio
	err = json.Unmarshal(buf.Bytes(), &aspects)
	if err != nil {
		return "", err
	}

	if aspects.Streams[0].Width == 16*aspects.Streams[0].Height/9 {
		return "16:9", nil
	}

	if aspects.Streams[0].Height == 16*aspects.Streams[0].Width/9 {
		return "9:16", nil
	}

	return "other", nil
}
