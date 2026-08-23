package com.example.streammateseriessvc.app.feather.services;

import com.example.streammateseriessvc.app.commonData.models.dtos.ActorLatestSeries;
import com.example.streammateseriessvc.app.commonData.models.dtos.CinemaRecordResponse;
import com.example.streammateseriessvc.app.commonData.models.entities.Actor;
import com.example.streammateseriessvc.app.commonData.models.enums.ImageType;
import com.example.streammateseriessvc.app.commonData.repositories.ActorRepository;
import com.example.streammateseriessvc.app.commonData.utils.UtilMethods;
import com.example.streammateseriessvc.app.exception.CommentNotFoundException;
import com.example.streammateseriessvc.app.exception.CommentNotOwnedException;
import com.example.streammateseriessvc.app.exception.SeriesNotFoundException;
import com.example.streammateseriessvc.app.feather.dtos.CheckForNewEpRequest;
import com.example.streammateseriessvc.app.feather.dtos.CommentReactionsResponse;
import com.example.streammateseriessvc.app.feather.dtos.CustomSeries;
import com.example.streammateseriessvc.app.feather.dtos.ReactorDto;
import com.example.streammateseriessvc.app.feather.models.CommentReaction;
import com.example.streammateseriessvc.app.feather.models.Episode;
import com.example.streammateseriessvc.app.feather.models.ReactionType;
import com.example.streammateseriessvc.app.feather.models.Series;
import com.example.streammateseriessvc.app.feather.models.SeriesComment;
import com.example.streammateseriessvc.app.feather.models.SeriesImage;
import com.example.streammateseriessvc.app.feather.repositories.SeriesCommentReactionRepository;
import com.example.streammateseriessvc.app.feather.repositories.SeriesCommentsRepository;
import com.example.streammateseriessvc.app.feather.repositories.SeriesImageRepository;
import com.example.streammateseriessvc.app.feather.repositories.SeriesRepository;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.google.gson.Gson;
import com.google.gson.JsonArray;
import com.google.gson.JsonElement;
import com.google.gson.JsonObject;
import jakarta.transaction.Transactional;
import lombok.extern.slf4j.Slf4j;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.data.domain.Pageable;
import org.springframework.retry.annotation.Backoff;
import org.springframework.retry.annotation.Retryable;
import org.springframework.scheduling.annotation.Async;
import org.springframework.stereotype.Service;
import org.springframework.transaction.support.TransactionTemplate;

import java.io.IOException;
import java.net.URI;
import java.net.URLEncoder;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.nio.charset.StandardCharsets;
import java.time.Instant;
import java.time.LocalDate;
import java.util.*;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.Executor;
import java.util.stream.StreamSupport;

@Slf4j
@Service
public class SeriesService {
    private final HttpClient httpClient;
    private final String TMDB_API_KEY = System.getenv("TMDB_API_KEY");
    private final String TMDB_BASE_URL = System.getenv("TMDB_BASE_URL");

    private final SeriesRepository seriesRepository;
    private final ActorRepository actorRepository;
    private final SeriesImageRepository seriesImageRepository;
    private final SeriesCommentsRepository seriesCommentsRepository;
    private final SeriesCommentReactionRepository seriesCommentReactionRepository;

    private final TransactionTemplate transactionTemplate;
    private final Executor asyncExecutor;

    @Autowired
    public SeriesService(SeriesRepository seriesRepository,
                         ActorRepository actorRepository,
                         SeriesImageRepository seriesImageRepository,
                         HttpClient httpClient,
                         SeriesCommentsRepository seriesCommentsRepository,
                         SeriesCommentReactionRepository seriesCommentReactionRepository,
                         TransactionTemplate transactionTemplate,
                         Executor asyncExecutor) {

        this.httpClient = httpClient;
        this.seriesRepository = seriesRepository;
        this.actorRepository = actorRepository;
        this.seriesImageRepository = seriesImageRepository;
        this.seriesCommentsRepository = seriesCommentsRepository;
        this.seriesCommentReactionRepository = seriesCommentReactionRepository;
        this.transactionTemplate = transactionTemplate;
        this.asyncExecutor = asyncExecutor;
    }

    @Transactional
    public void postComment(String authorUsername, String authorFullName,
                            String authorImgURL, String commentText,
                            String createdAt,
                            String authorId,
                            String movieId) {

        UUID id = UUID.fromString(movieId);
        Series series = this.seriesRepository.findById(id)
                .orElseThrow(() -> new SeriesNotFoundException("Series is not found!"));

        SeriesComment comment = new SeriesComment();
        comment.setAuthorUsername(authorUsername);
        comment.setAuthorFullName(authorFullName);
        comment.setAuthorImgURL(authorImgURL);
        comment.setCommentText(commentText);
        comment.setCreatedAt(createdAt);
        comment.setSeries(series);
        comment.setAuthorId(authorId);

        series.getSeriesComments().add(comment);
        this.seriesRepository.save(series);
    }

    public List<SeriesComment> getNext10Comments(int order, UUID currentCinemaRecordId) {
        int offset = (order - 1) * 10;  // Преобразуване на order в offset
        List<Object[]> next10Comments = this.seriesRepository.getNext10Comments(offset, currentCinemaRecordId);

        List<SeriesComment> seriesComments = new ArrayList<>();

        for (Object[] comment : next10Comments) {
            SeriesComment seriesComment = new SeriesComment();

            seriesComment.setId((UUID) comment[0]);
            seriesComment.setCommentText((String) comment[1]);
            seriesComment.setAuthorUsername((String) comment[2]);
            seriesComment.setAuthorFullName((String) comment[3]);
            seriesComment.setAuthorImgURL((String) comment[4]);
            seriesComment.setAuthorId((String) comment[5]);
            seriesComment.setRating((Double) comment[6]);
            seriesComment.setCreatedAt(comment[7].toString()); // Това ще работи

            seriesComments.add(seriesComment);
        }

        return seriesComments;
    }

    @Transactional
    public void deleteSeriesComment(String commentId, String seriesId, String requesterId) {
        UUID currentSeriesId = UUID.fromString(seriesId);
        UUID currentCommentId = UUID.fromString(commentId);

        Series series = this.seriesRepository.findById(currentSeriesId)
                .orElseThrow(() -> new SeriesNotFoundException("Series not found!"));

        SeriesComment commentToDelete = series.getSeriesComments().stream()
                .filter(comment -> comment.getId().equals(currentCommentId))
                .findFirst()
                .orElseThrow(() -> new CommentNotFoundException("Comment not found!"));

        if (!commentToDelete.getAuthorId().equals(requesterId)) {
            throw new CommentNotOwnedException("Comment " + commentId + " does not belong to clerkId " + requesterId);
        }

        // Reactions carry a not-null FK to the comment, so they have to go
        // first or the delete below would violate that constraint.
        this.seriesCommentReactionRepository.deleteByComment_Id(currentCommentId);

        series.getSeriesComments().remove(commentToDelete);
        this.seriesCommentsRepository.delete(commentToDelete);
        this.seriesRepository.save(series);
    }

    @Transactional
    public void reactToComment(String commentId, String reactionType,
                               String userId, String username, String fullName, String imgURL) {

        UUID currentCommentId = UUID.fromString(commentId);
        SeriesComment comment = this.seriesCommentsRepository.findById(currentCommentId)
                .orElseThrow(() -> new CommentNotFoundException("Comment not found!"));

        ReactionType requestedType = ReactionType.valueOf(reactionType.toUpperCase(Locale.ROOT));

        Optional<CommentReaction> existing = this.seriesCommentReactionRepository
                .findByComment_IdAndUserId(currentCommentId, userId);

        if (existing.isPresent()) {
            CommentReaction reaction = existing.get();
            if (reaction.getReactionType() == requestedType) {
                // Same button clicked again — un-react.
                this.seriesCommentReactionRepository.delete(reaction);
            } else {
                reaction.setReactionType(requestedType);
                this.seriesCommentReactionRepository.save(reaction);
            }
            return;
        }

        CommentReaction reaction = new CommentReaction();
        reaction.setComment(comment);
        reaction.setUserId(userId);
        reaction.setUsername(username);
        reaction.setFullName(fullName);
        reaction.setImgURL(imgURL);
        reaction.setReactionType(requestedType);
        reaction.setCreatedAt(Instant.now().toString());
        this.seriesCommentReactionRepository.save(reaction);
    }

    public Map<String, CommentReactionsResponse> getReactionsForComments(List<UUID> commentIds) {
        Map<String, CommentReactionsResponse> result = new HashMap<>();
        for (UUID id : commentIds) {
            result.put(id.toString(), new CommentReactionsResponse(new ArrayList<>(), new ArrayList<>()));
        }

        List<CommentReaction> allReactions = this.seriesCommentReactionRepository.findByComment_IdIn(commentIds);
        for (CommentReaction reaction : allReactions) {
            CommentReactionsResponse response = result.get(reaction.getComment().getId().toString());
            ReactorDto reactor = new ReactorDto(reaction.getUserId(), reaction.getUsername(),
                    reaction.getFullName(), reaction.getImgURL(), reaction.getCreatedAt());

            if (reaction.getReactionType() == ReactionType.LIKE) response.getLikes().add(reactor);
            else response.getDislikes().add(reactor);
        }

        return result;
    }

    @Transactional
    public void updateSeriesComment(String commentId, String seriesId, String commentText, String requesterId) {
        UUID currentSeriesId = UUID.fromString(seriesId);
        UUID currentCommentId = UUID.fromString(commentId);

        Series series = this.seriesRepository.findById(currentSeriesId)
                .orElseThrow(() -> new SeriesNotFoundException("Series not found!"));

        SeriesComment commentToUpdate = series.getSeriesComments().stream()
                .filter(comment -> comment.getId().equals(currentCommentId))
                .findFirst()
                .orElseThrow(() -> new CommentNotFoundException("Comment not found!"));

        if (!commentToUpdate.getAuthorId().equals(requesterId)) {
            throw new CommentNotOwnedException("Comment " + commentId + " does not belong to clerkId " + requesterId);
        }

        commentToUpdate.setCommentText(commentText);
        this.seriesCommentsRepository.save(commentToUpdate);
    }

    @Async
    public CompletableFuture<List<SeriesImage>> extractDetailsImages(JsonArray backdropsJsonAr, ImageType imageType, int limit) {
        List<SeriesImage> backdropImages = new ArrayList<>();

        int count = 0;
        for (JsonElement jsonElement : backdropsJsonAr) {
            SeriesImage image = new SeriesImage();

            if (imageType.equals(ImageType.BACKDROP)) image.setImageType(ImageType.BACKDROP);
            else image.setImageType(ImageType.POSTER);

            backdropImages.add(image.setImageURL(jsonElement.getAsJsonObject().get("file_path")
                    .getAsString()));

            if (count++ == limit) break;
        }

        return CompletableFuture.completedFuture(backdropImages);
    }

    public List<CinemaRecordResponse> getEveryThirtySeries(Pageable pageable) {
        List<Object[]> rawData = seriesRepository.getThirthySeriesRawData(pageable);

        List<CinemaRecordResponse> dtos = rawData.stream().map(obj ->
                new CinemaRecordResponse(
                        (UUID) obj[0],
                        (String) obj[1], // tmdb_id
                        (String) obj[2],  // title
                        (String) obj[3],  // posterImgURL
                        (String) obj[4],  // releaseDate
                        (String) obj[5]   // tmdbRating
                )
        ).toList();

        return dtos;
    }

    public long getAllSeriesCount() {
        return this.seriesRepository.count();
    }

    public Series getConcreteSeriesDetails(UUID movieId) {
        return this.seriesRepository.findById(movieId).orElseThrow();
    }

    public List<CinemaRecordResponse> getSeriesByTitle(String title) {
        List<Object[]> rawData = this.seriesRepository.findByTitleOrSearchTagContainingIgnoreCase(title);

        List<CinemaRecordResponse> dtos = rawData.stream().map(obj ->
                new CinemaRecordResponse(
                        (UUID) obj[0],
                        (String) obj[1], // tmdb_id
                        (String) obj[2],  // title
                        (String) obj[3],  // posterImgURL
                        (String) obj[4],  // releaseDate
                        (String) obj[5]   // tmdbRating
                )
        ).toList();

        return dtos;
    }

    public long getSearchedSeriesCount(String title) {
        return this.seriesRepository.findSeriesCountByTitleOrSearchTagContainingIgnoreCase(title);
    }

    public long findSeriesCountByGenre(String genres) {
        return this.seriesRepository.findSeriesCountByGenre(genres);
    }

    public List<CinemaRecordResponse> getNextTwentySeriesByGenre(String genre, Pageable pageable) {
        int size = pageable.getPageSize();  // Получаваме размера на страницата (напр. 20)
        int offset = pageable.getPageNumber() * size;  // Пресмятаме OFFSET (page * size)

        Set<Object[]> seriesByGenres = this.seriesRepository.findByGenreNextTwentySeries(genre, size, offset);
        List<CinemaRecordResponse> dtos = seriesByGenres.stream().map(obj ->
                new CinemaRecordResponse(
                        (UUID) obj[0],
                        (String) obj[1], // tmdb_id
                        (String) obj[2],  // title
                        (String) obj[3],  // posterImgURL
                        (String) obj[4],  // releaseDate
                        (String) obj[5]   // tmdbRating
                )
        ).toList();

        return dtos;
    }

    public List<CinemaRecordResponse> getDiscoverSeries(String genre, String year, String actorName, String sort, Pageable pageable) {
        int size = pageable.getPageSize();
        int offset = pageable.getPageNumber() * size;

        List<Object[]> rawData = this.seriesRepository.discoverSeries(genre, year, actorName, sort, size, offset);
        return rawData.stream().map(obj ->
                new CinemaRecordResponse(
                        (UUID) obj[0],
                        (String) obj[1], // tmdb_id
                        (String) obj[2],  // title
                        (String) obj[3],  // posterImgURL
                        (String) obj[4],  // releaseDate
                        (String) obj[5]   // tmdbRating
                )
        ).toList();
    }

    public long getDiscoverSeriesCount(String genre, String year, String actorName) {
        return this.seriesRepository.discoverSeriesCount(genre, year, actorName);
    }

    public List<Actor> suggestActors(String query) {
        return this.actorRepository.suggestActors(query, 8);
    }

    @Async
    public CompletableFuture<Void> searchForSeries(String seriesName) {
        if (seriesName.trim().isEmpty()) return new CompletableFuture<Void>();

        return CompletableFuture.supplyAsync(() -> {
            try {
                String encodedName = URLEncoder.encode(seriesName, StandardCharsets.UTF_8);
                String searchQuery = TMDB_BASE_URL + "/3/search/tv?api_key=" + TMDB_API_KEY + "&query="
                        + encodedName;

                HttpRequest request = HttpRequest.newBuilder().uri(URI.create(searchQuery)).build();
                HttpResponse<String> response = this.httpClient.send(request, HttpResponse.BodyHandlers.ofString());

                if (response.statusCode() == 200) {
                    JsonObject jsonObject = new Gson().fromJson(response.body(), JsonObject.class);
                    JsonArray resultsArray = jsonObject.getAsJsonArray("results");

                    for (JsonElement jsonElement : resultsArray) {
                        JsonObject jsonObj = jsonElement.getAsJsonObject();

                        Series series = new Series();

                        String seriesID = UtilMethods.getJsonValue(jsonObj, "id");
                        String title = UtilMethods.getJsonValue(jsonObj, "name");
                        String description = UtilMethods.getJsonValue(jsonObj, "overview");
                        String releaseDate = UtilMethods.getJsonValue(jsonObj, "first_air_date");
                        String backgroundIMG = UtilMethods.getJsonValue(jsonObj, "backdrop_path");
                        String posterIMG = UtilMethods.getJsonValue(jsonObj, "poster_path");
                        String seriesRating = UtilMethods.getJsonValue(jsonObj, "vote_average");
                        String trailerURL = getTrailerFromApiAndAddHimToDB(seriesID);

                        if (posterIMG.trim().isEmpty()) continue;
                        if (releaseDate.trim().isEmpty()) continue;
                        if (LocalDate.parse(releaseDate).isAfter(LocalDate.now())) continue;
                        if (LocalDate.parse(releaseDate).getYear() < 2000) continue;
                        if (seriesRating.equals("0.0")) continue;

                        UtilMethods utilMethods = new UtilMethods();
                        String castURL = TMDB_BASE_URL + "/3/tv/" + seriesID + "/credits" + "?api_key=" + TMDB_API_KEY;

                        // Стартираме асинхронни операции:
                        CompletableFuture<List<Actor>> asyncActors = utilMethods.extractActors(
                                castURL, this.httpClient, TMDB_BASE_URL, TMDB_API_KEY, asyncExecutor);
                        CompletableFuture<Boolean> extractImages = extractImagesAsync(seriesID, series);
                        CompletableFuture<Boolean> extractedSeasons = extractSeasonsAsync(seriesID, series);

                        // Изчакваме резултатите
                        List<Actor> actors = asyncActors.get();
                        if (actors.isEmpty()) continue;
                        if (!extractImages.get()) continue;
                        if (!extractedSeasons.get()) continue;
                        addAllCast(actors, series);

                        // Запазвам крайният обект
                        series.setTitle(title).setDescription(description)
                                .setReleaseDate(releaseDate).setBackgroundImg_URL(backgroundIMG).setPosterImgURL(posterIMG)
                                .setTmdbRating(seriesRating).setSearchTag(seriesName)
                                .setTrailerURL(trailerURL)
                                .setTmdbId(seriesID)
                                .setCreatedAt(Instant.now());

                        saveSeries(title, posterIMG, series);  // Запазвам крайният обект...
                    }
                }

            } catch (Exception e) {
                e.printStackTrace();
            }
            return null;
        }, asyncExecutor);
    }

    public String getTrailerFromApiAndAddHimToDB(String tmdbSerieId) throws IOException, InterruptedException {
        String searchQuery = TMDB_BASE_URL + String.format("/3/tv/%s/videos?api_key=%s", tmdbSerieId, TMDB_API_KEY);

        HttpRequest request = HttpRequest.newBuilder().uri(URI.create(searchQuery)).build();
        HttpResponse<String> response = this.httpClient.send(request, HttpResponse.BodyHandlers.ofString());

        ObjectMapper mapper = new ObjectMapper();
        JsonNode root = mapper.readTree(response.body());
        JsonNode results = root.get("results");

        if (results != null && results.isArray() && results.size() > 0) {

            JsonNode trailer = StreamSupport.stream(results.spliterator(), false)
                    .filter(video -> "Trailer".equals(video.get("type").asText()))
                    .filter(video -> "YouTube".equals(video.get("site").asText()))
                    .findFirst()
                    .orElse(null);

            if (trailer != null) {
                String key = trailer.get("key").asText();

                String trailerUrl = "https://www.youtube.com/watch?v=" + key;
                System.out.println(trailerUrl);

                // Return Trailer ULR:
                return trailerUrl;
            }
        }

        return "";
    }

    @Async
    public CompletableFuture<Boolean> extractImagesAsync(String seriesID, Series series) {
        String searchQuery = TMDB_BASE_URL + "/3/tv/" + seriesID + "/images?api_key=" + TMDB_API_KEY;
        HttpRequest request = HttpRequest.newBuilder().uri(URI.create(searchQuery)).build();

        return CompletableFuture.supplyAsync(() -> {
            try {
                HttpResponse<String> response = this.httpClient.send(request, HttpResponse.BodyHandlers.ofString());

                if (response.statusCode() == 200) {
                    JsonObject jsonObject = new Gson().fromJson(response.body(), JsonObject.class);
                    JsonArray backdropsJsonAr = jsonObject.getAsJsonArray("backdrops");
                    JsonArray postersJsonAr = jsonObject.getAsJsonArray("posters");

                    CompletableFuture<List<SeriesImage>> allBackdropImgsFuture = extractDetailsImages(backdropsJsonAr, ImageType.BACKDROP, 29);
                    CompletableFuture<List<SeriesImage>> allPosterImages = extractDetailsImages(postersJsonAr, ImageType.POSTER, 8);

                    List<SeriesImage> allImages = new ArrayList<>();
                    allImages.addAll(allBackdropImgsFuture.get());
                    allImages.addAll(allPosterImages.get());

                    if (allImages.size() < 8) return false;
                    series.addAllImages(allImages);
                }

            } catch (Exception exception) {
                exception.printStackTrace();
            }

            return true;
        }, asyncExecutor);
    }


    @Async
    public CompletableFuture<Boolean> extractSeasonsAsync(String seriesID, Series series) {
        return CompletableFuture.supplyAsync(() -> {
            String searchQuery = TMDB_BASE_URL + "/3/tv/" + seriesID + "?api_key=" + TMDB_API_KEY;
            HttpRequest request = HttpRequest.newBuilder().uri(URI.create(searchQuery)).build();

            try {
                HttpResponse<String> response = this.httpClient.send(request, HttpResponse.BodyHandlers.ofString());

                if (response.statusCode() == 200) {
                    JsonObject jsonObject = new Gson().fromJson(response.body(), JsonObject.class);
                    JsonArray allSeasons = jsonObject.getAsJsonArray("seasons");

                    StringBuilder genres = new StringBuilder();
                    jsonObject.getAsJsonArray("genres").forEach(genre -> {
                        genres.append(genre.getAsJsonObject().get("name")).append(",");
                    });

                    if (genres.length() > 1) genres.setCharAt(genres.length() - 1, '.');
                    series.setGenres(genres.toString());

                    for (JsonElement season : allSeasons) {
                        JsonObject jsonObj = season.getAsJsonObject();
                        String airDate = UtilMethods.getJsonValue(jsonObj, "air_date");
                        String seasonNumber = UtilMethods.getJsonValue(jsonObj, "season_number");

                        if (airDate.trim().isEmpty()) continue;
                        if (LocalDate.parse(airDate).isAfter(LocalDate.now())) continue;
                        if (seasonNumber.equals("0")) continue;
                        extractSeasonDetails(seriesID, seasonNumber, series).join();
                    }
                }

            } catch (Exception exception) {
                log.error("e: ", exception);
            }

            return true;
        }, asyncExecutor);
    }

    @Async
    public CompletableFuture<Boolean> extractSeasonDetails(String seriesID, String seasonNumber, Series series) {
        return CompletableFuture.supplyAsync(() -> {
            String searchQuery = TMDB_BASE_URL + "/3/tv/" + seriesID + "/season/" + seasonNumber + "?api_key=" + TMDB_API_KEY;
            HttpRequest request = HttpRequest.newBuilder().uri(URI.create(searchQuery)).build();

            try {
                HttpResponse<String> response = this.httpClient.send(request, HttpResponse.BodyHandlers.ofString());

                if (response.statusCode() == 200) {
                    JsonObject jsonObject = new Gson().fromJson(response.body(), JsonObject.class);
                    JsonArray seasonEpisodes = jsonObject.getAsJsonArray("episodes");

                    List<Episode> allSeasonEpisodes = new ArrayList<>();
                    for (JsonElement el : seasonEpisodes) {
                        JsonObject episode = el.getAsJsonObject();

                        String episodeTitle = UtilMethods.getJsonValue(episode, "name");
                        String airDate = UtilMethods.getJsonValue(episode, "air_date");
                        String runtime = UtilMethods.getJsonValue(episode, "runtime");
                        String thumbnailIMG = UtilMethods.getJsonValue(episode, "still_path");
                        String description = UtilMethods.getJsonValue(episode, "overview");
                        String seasonNum = UtilMethods.getJsonValue(episode, "season_number");
                        String episodeNumber = UtilMethods.getJsonValue(episode, "episode_number");
                        String tmdbRating = UtilMethods.getJsonValue(episode, "vote_average");

                        if (airDate.trim().isEmpty()) continue;
                        if (LocalDate.parse(airDate).isAfter(LocalDate.now())) continue;
                        String VidURL = "https://vidsrc.icu/embed/tv/" + seriesID + "/" + seasonNum + "/" + episodeNumber;

                        allSeasonEpisodes.add(new Episode().setPosterImgURL(thumbnailIMG).setEpisodeTitle(episodeTitle)
                                .setSeason(seasonNum).setEpisodeNumber(episodeNumber)
                                .setAirDate(airDate).setDescription(description).setRuntime(runtime)
                                .setTmdbRating(tmdbRating).setVideoURL(VidURL));
                    }

                    series.addAllEpisodes(allSeasonEpisodes);
                    return true;
                }

            } catch (Exception exception) {
                log.error("e: ", exception);
            }

            return false;
        }, asyncExecutor);
    }

    public void saveSeries(String cinemaRecTitle, String cinemaRecPosterImage, Series series) {
        transactionTemplate.execute(status -> {
            Optional<Series> cinemaRecResponse = this.seriesRepository.findByTitleAndPosterImgURL(cinemaRecTitle, cinemaRecPosterImage);

            if (cinemaRecResponse.isEmpty()) {
                // "Присвояваме" актьорите към текущата сесия
                List<Actor> managedActors = new ArrayList<>();
                for (Actor actor : series.getCastList()) {
                    if (actor.getId() != null) {
                        // Ако актьорът вече е в базата, зареждаме го отново
                        Actor managedActor = this.actorRepository.findById(actor.getId()).orElse(actor);
                        managedActors.add(managedActor);
                    } else {
                        // Ако няма ID, значи е нов – го запазваме, за да получим ID и управляван екземпляр
                        managedActors.add(this.actorRepository.save(actor));
                    }
                }
                series.setCastList(managedActors);
                this.seriesRepository.save(series);
            }
            return null;
        });
    }

    public void addAllCast(List<Actor> allCast, Series series) {
        transactionTemplate.execute(status -> {
            int count = 0;

            for (Actor actor : allCast) {
                Optional<Actor> existingActor = this.actorRepository
                        .findByNameInRealLifeAndImageURL(actor.getNameInRealLife(), actor.getImageURL());

                if (existingActor.isPresent()) {
                    actor = existingActor.get();
                }

                // Добавяме връзката между актьора и филма
                if (!series.getCastList().contains(actor)) {
                    series.getCastList().add(actor);
                }

                // Добавяме филма към списъка на актьора
                if (!actor.getSeriesParticipations().contains(series)) {
                    actor.getSeriesParticipations().add(series);
                }

                if (count++ == 25) return true;
            }

            return true;
        });
    }

    public List<ActorLatestSeries> getActorLatestSeries(final String imdb_id) {
        List<Object[]> responseData = seriesRepository.getActorLatestSeries(imdb_id);
        List<ActorLatestSeries> actorLatestSeries = new ArrayList<>();

        responseData.forEach(serie -> {
            actorLatestSeries.add(ActorLatestSeries.builder()
                    .seriesId(serie[0].toString())
                    .tmdbId(serie[1].toString())
                    .posterURL(serie[2].toString())
                    .title(serie[3].toString())
                    .tmdbRating(serie[4].toString())
                    .TYPE("SERIES")
                    .build());
        });

        return actorLatestSeries;
    }

    public List<CinemaRecordResponse> searchSeriesMatchingResults(String searchTitle) {
        List<Object[]> response = seriesRepository.searchSeriesMatchingResults(searchTitle);

        List<CinemaRecordResponse> dtos = response.stream().map(obj ->
                new CinemaRecordResponse(
                        (UUID) obj[0],
                        (String) obj[1], // tmdb_id
                        (String) obj[2],  // title
                        (String) obj[3],  // posterImgURL
                        (String) obj[4],  // releaseDate
                        (String) obj[5]   // tmdbRating
                )
        ).toList();

        return dtos;
    }

    @Transactional
    @Retryable(backoff = @Backoff(delay = 2000)) // забавяне между опитите в ms
    public void checkForNewEpisodes(CheckForNewEpRequest checkForNewEpRequest) {
        // 1. Remove The Series:
        UUID id = UUID.fromString(checkForNewEpRequest.getId());
        seriesRepository.deleteById(id);
        seriesRepository.flush();

        try {
            Thread.sleep(1000);
        } catch (InterruptedException e) {
            e.printStackTrace();
        }

        // 2. Make Request for The Removed Series:
        searchForSeries(checkForNewEpRequest.getTitle());
    }

//    public void addSeriesIdProperty() {
//        List<Series> allSeries = this.seriesRepository.getAllSeries();
//
//        for (Series serie : allSeries) {
//            String videoURLForCurrentSerie = this.seriesRepository.getVideoURLForCurrentSerie(serie.getId());
//            String tmdbSeriesId = exctractTMDBSeriesIdFromVideoURL(videoURLForCurrentSerie);
//
//            serie.setTmdbId(tmdbSeriesId);
//            this.seriesRepository.save(serie);
//        }
//    }

    public String exctractTMDBSeriesIdFromVideoURL(String url) {
        String[] parts = url.split("/");
        return parts[5];
    }

    public Series getSeriesByTmdbId(String tmdbId) {
        Series serie = this.seriesRepository.findByTmdbId(tmdbId);
        return serie;
    }
}