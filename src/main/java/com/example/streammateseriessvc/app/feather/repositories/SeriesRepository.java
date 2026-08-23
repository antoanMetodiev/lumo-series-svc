package com.example.streammateseriessvc.app.feather.repositories;

import com.example.streammateseriessvc.app.feather.dtos.CustomSeries;
import com.example.streammateseriessvc.app.feather.models.Series;
import org.springframework.data.domain.Pageable;
import org.springframework.data.jpa.repository.JpaRepository;
import org.springframework.data.jpa.repository.Query;
import org.springframework.data.repository.query.Param;
import org.springframework.stereotype.Repository;

import java.util.List;
import java.util.Optional;
import java.util.Set;
import java.util.UUID;

@Repository
public interface SeriesRepository extends JpaRepository<Series, UUID> {
    Optional<Series> findByTitleAndPosterImgURL(String cinemaRecTitle, String cinemaRecPosterImage);

    @Query(value = "SELECT id, tmdb_id, title, poster_img_url, release_date, tmdb_rating FROM series ORDER BY created_at DESC",
            nativeQuery = true)
    List<Object[]> getThirthySeriesRawData(Pageable pageable);

    @Query(value = "SELECT id, tmdb_id,  title, poster_img_url, release_date, tmdb_rating " +
            "FROM series WHERE LOWER(title) LIKE LOWER(CONCAT('%', :title, '%'))" +
            " OR LOWER(search_tag) LIKE LOWER(CONCAT('%', :title, '%'))", nativeQuery = true)
    List<Object[]> findByTitleOrSearchTagContainingIgnoreCase(@Param("title") String title);

    @Query(value = "SELECT count(*) FROM series WHERE LOWER(title) LIKE LOWER(CONCAT('%', :title, '%'))" +
            " OR LOWER(search_tag) LIKE LOWER(CONCAT('%', :title, '%'))", nativeQuery = true)
    long findSeriesCountByTitleOrSearchTagContainingIgnoreCase(@Param("title") String title);

    @Query(value = "SELECT COUNT(*) FROM series WHERE LOWER(genres) LIKE LOWER(CONCAT('%', :genres, '%'))", nativeQuery = true)
    long findSeriesCountByGenre(@Param("genres") String genres);

    @Query(value = "SELECT id, tmdb_id,  title, poster_img_url, release_date, tmdb_rating FROM series WHERE LOWER(genres) LIKE LOWER(CONCAT('%', :genre, '%')) ORDER BY created_at DESC LIMIT :size OFFSET :offset", nativeQuery = true)
    Set<Object[]> findByGenreNextTwentySeries(@Param("genre") String genre, @Param("size") int size, @Param("offset") int offset);

    // Combinable discovery filters (genre/year/actor) + selectable sort, all optional —
    // see DiscoverFilters on the frontend. tmdb_rating is stored as a String, hence the
    // NULLIF+CAST when sorting by it, or a plain string sort would order "10" before "9.1".
    @Query(value = "SELECT s.id, s.tmdb_id, s.title, s.poster_img_url, s.release_date, s.tmdb_rating " +
            "FROM series s " +
            "WHERE (:genre IS NULL OR LOWER(s.genres) LIKE LOWER(CONCAT('%', :genre, '%'))) " +
            "AND (:year IS NULL OR s.release_date LIKE CONCAT(:year, '%')) " +
            "AND (:actorName IS NULL OR EXISTS (" +
            "  SELECT 1 FROM series_actors sa JOIN actors a ON a.id = sa.actor_id " +
            "  WHERE sa.series_id = s.id AND LOWER(a.name_in_real_life) LIKE LOWER(CONCAT('%', :actorName, '%'))" +
            ")) " +
            "ORDER BY " +
            "  CASE WHEN :sort = 'top_rated' THEN CAST(NULLIF(s.tmdb_rating, '') AS DOUBLE PRECISION) END DESC NULLS LAST, " +
            "  CASE WHEN :sort = 'oldest' THEN s.release_date END ASC, " +
            "  CASE WHEN :sort = 'newest' OR :sort IS NULL THEN s.release_date END DESC, " +
            "  s.created_at DESC " +
            "LIMIT :size OFFSET :offset", nativeQuery = true)
    List<Object[]> discoverSeries(@Param("genre") String genre, @Param("year") String year,
                                  @Param("actorName") String actorName, @Param("sort") String sort,
                                  @Param("size") int size, @Param("offset") int offset);

    @Query(value = "SELECT COUNT(*) FROM series s " +
            "WHERE (:genre IS NULL OR LOWER(s.genres) LIKE LOWER(CONCAT('%', :genre, '%'))) " +
            "AND (:year IS NULL OR s.release_date LIKE CONCAT(:year, '%')) " +
            "AND (:actorName IS NULL OR EXISTS (" +
            "  SELECT 1 FROM series_actors sa JOIN actors a ON a.id = sa.actor_id " +
            "  WHERE sa.series_id = s.id AND LOWER(a.name_in_real_life) LIKE LOWER(CONCAT('%', :actorName, '%'))" +
            "))", nativeQuery = true)
    long discoverSeriesCount(@Param("genre") String genre, @Param("year") String year, @Param("actorName") String actorName);


    @Query(value =
            "SELECT id, comment_text, author_username, author_full_name, author_img_url, " +
                    "author_id, rating, created_at " +
                    "FROM series_comments " +
                    "WHERE series_id = :currentCinemaRecordId " +
                    "ORDER BY created_at DESC " +
                    "LIMIT 10 OFFSET :offset",
            nativeQuery = true)
    List<Object[]> getNext10Comments(@Param("offset") int offset,
                                     @Param("currentCinemaRecordId") UUID currentCinemaRecordId);


//    @Query(value = "SELECT * FROM series WHERE video_url = :movieId", nativeQuery = true)
//    Optional<Series> findByVideoURL(@Param("movieId") String movieId);


    @Query(value = "SELECT \n" +
            "s.id AS id,\n" +
            "s.tmdb_id, \n" +
            "s.poster_img_url AS posterURL,\n" +
            "s.title AS title,\n" +
            "s.tmdb_rating AS tmdbRating,\n" +
            "s.release_date AS releaseDate\n" +
            "FROM series s\n" +
            "JOIN series_actors sa ON sa.series_id = s.id\n" +
            "JOIN actors a ON sa.actor_id = a.id\n" +
            "WHERE a.imdb_id = :imdb_id;", nativeQuery = true)
    List<Object[]> getActorLatestSeries(@Param("imdb_id") String imdb_id);

    @Query(value = "SELECT id, tmdb_id,  title, poster_img_url, release_date, tmdb_rating FROM series WHERE title ILIKE CONCAT('%', :searchTitle, '%') LIMIT 5", nativeQuery = true)
    List<Object[]> searchSeriesMatchingResults(@Param("searchTitle") String searchTitle);



    // TEMP CODE -------------->>>>>

    @Query(value = "SELECT DISTINCT s.id, s.title FROM series s\n" +
            "JOIN episodes e ON e.series_id = s.id", nativeQuery = true)
    List<CustomSeries> getAllSeriesIds();

    @Query(value = "SELECT e.video_url FROM series s\n" +
            "JOIN episodes e ON e.series_id = s.id\n" +
            "WHERE e.series_id = :currentSerieId LIMIT 1;", nativeQuery = true)
    String getVideoURLForCurrentSerie(@Param("currentSerieId") UUID currentSerieId);


    @Query(value = "SELECT * FROM series;", nativeQuery = true)
    List<Series> getAllSeries();

    @Query(value = "SELECT * FROM series WHERE tmdb_id = :tmdbId ", nativeQuery = true)
    Series findByTmdbId(@Param("tmdbId") String tmdbId);

    // ---------------- ->>>>>
}
