package com.example.streammateseriessvc.app.feather.dtos;

import lombok.AllArgsConstructor;
import lombok.Data;
import lombok.NoArgsConstructor;

@Data
@AllArgsConstructor
@NoArgsConstructor
public class ReactorDto {

    private String userId;
    private String username;
    private String fullName;
    private String imgURL;
    private String createdAt;
}
